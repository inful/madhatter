package web

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHandleUserDeactivate_ConcurrentAdminsLeaveOneAdmin pins the
// invariant the single-statement deactivation buys: two admins who
// deactivate each other at the same time cannot leave the app with
// nobody able to administer it.
//
// The guard ("is another admin left?") and the write are one
// statement, so SQLite's single writer serializes the two
// deactivations: the second statement sees the first one's write and
// is refused. With the guard as a separate SELECT, both admins read
// "two admins left" and both wrote — and CreateUserAsFirstAdmin then
// made the next person to complete the OAuth flow a full admin,
// without approval.
//
// The trigger below makes the write slow. That is what puts both
// requests' reads inside the window the two-statement guard had: the
// second request reads "two admins" while the first request's write
// is still in flight.
func TestHandleUserDeactivate_ConcurrentAdminsLeaveOneAdmin(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, _ := newApprovalHandler(t, db)
	ctx := context.Background()

	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS deactivation_log (id INTEGER PRIMARY KEY AUTOINCREMENT, note TEXT)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `
CREATE TRIGGER IF NOT EXISTS slow_deactivation
AFTER UPDATE ON users
WHEN OLD.is_active = 1 AND NEW.is_active = 0
BEGIN
    INSERT INTO deactivation_log (note)
    SELECT 'deactivated' FROM (
        WITH RECURSIVE seq(value) AS (
            SELECT 1 UNION ALL SELECT value + 1 FROM seq WHERE value < 50000
        ) SELECT value FROM seq
    );
END`)
	require.NoError(t, err)

	const rounds = 10
	for round := range rounds {
		adminA, err := db.GetQueries().CreateActiveUser(ctx,
			activeUserParams(fmt.Sprintf("race-admin-a-%d", round), fmt.Sprintf("race-a-%d@example.com", round), "Admin A", 1))
		require.NoError(t, err)
		adminB, err := db.GetQueries().CreateActiveUser(ctx,
			activeUserParams(fmt.Sprintf("race-admin-b-%d", round), fmt.Sprintf("race-b-%d@example.com", round), "Admin B", 1))
		require.NoError(t, err)

		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, pair := range [][2]string{{adminA.ID, adminB.ID}, {adminB.ID, adminA.ID}} {
			wg.Add(1)
			go func(target, actor string) {
				defer wg.Done()
				req := buildDeactivateRequest(target)
				req = withAdminContext(req, actor)
				rec := httptest.NewRecorder()
				<-start
				h.handleUserDeactivate(rec, req)
			}(pair[0], pair[1])
		}
		close(start)
		wg.Wait()

		admins, err := db.GetQueries().CountAdmins(ctx)
		require.NoError(t, err)
		require.GreaterOrEqual(t, admins, int64(1),
			"round %d: an active admin must remain after two admins deactivated each other", round)
	}
}

// TestHandleUserDeactivate_LastAdminIsRefused pins the other half:
// the deactivation of the only admin is refused, and the row keeps
// its audit trail.
func TestHandleUserDeactivate_LastAdminIsRefused(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, _ := newApprovalHandler(t, db)
	ctx := context.Background()

	soloAdmin, err := db.GetQueries().CreateActiveUser(ctx,
		activeUserParams("solo-admin-atomic", "solo-atomic@example.com", "Solo", 1))
	require.NoError(t, err)

	req := buildDeactivateRequest(soloAdmin.ID)
	req = withAdminContext(req, soloAdmin.ID)
	rec := httptest.NewRecorder()
	h.handleUserDeactivate(rec, req)

	require.Equal(t, http.StatusForbidden, rec.Code,
		"the only admin must not be deactivate-able (body %q)", rec.Body.String())
	assert.Contains(t, rec.Body.String(), "refusing to deactivate the last admin")

	post, err := db.GetQueries().GetUserByID(ctx, soloAdmin.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), post.IsActive.Int64, "the only admin must remain active")
	assert.False(t, post.DeactivatedAt.Valid, "the only admin must not have been deactivated")
}

// TestHandleUserDeny_RefusesDeactivatedUser pins the audit trail:
// a user an admin deactivated is reactivated, not denied. Denying
// deletes the row, the sessions and the OAuth tokens — the team page
// shows the deactivated row as the record of what happened, so the
// deny must refuse it.
func TestHandleUserDeny_RefusesDeactivatedUser(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, _ := newApprovalHandler(t, db)
	ctx := context.Background()

	admin, err := db.GetQueries().CreateActiveUser(ctx,
		activeUserParams("admin-deny-deactivated", "admin-deny-deactivated@example.com", "Admin", 1))
	require.NoError(t, err)
	deactivated, err := db.GetQueries().CreateActiveUser(ctx,
		activeUserParams("deactivated-deny", "deactivated-deny@example.com", "Deactivated", 0))
	require.NoError(t, err)
	_, err = db.GetQueries().DeactivateUserUnlessLastAdmin(ctx, deactivated.ID)
	require.NoError(t, err)

	req := buildDenyRequest(deactivated.ID)
	req = withAdminContext(req, admin.ID)
	rec := httptest.NewRecorder()
	h.handleUserDeny(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code,
		"denying a deactivated user must be refused (body %q)", rec.Body.String())
	assert.Contains(t, rec.Body.String(), "deactivated users are reactivated, not denied")

	// The row and its audit trail survive.
	post, err := db.GetQueries().GetUserByID(ctx, deactivated.ID)
	require.NoError(t, err, "the deactivated user's row must not be deleted")
	assert.Equal(t, int64(0), post.IsActive.Int64)
	assert.True(t, post.DeactivatedAt.Valid, "the audit trail must survive")
}

// TestHandleUserReactivate_RefusesPendingUser pins that the
// reactivate route is not a second, undocumented approve: a pending
// user (is_active = 0, deactivated_at IS NULL) is approved through
// /approve, and this route refuses it.
func TestHandleUserReactivate_RefusesPendingUser(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, _ := newApprovalHandler(t, db)
	ctx := context.Background()

	admin, err := db.GetQueries().CreateActiveUser(ctx,
		activeUserParams("admin-reactivate-pending", "admin-reactivate-pending@example.com", "Admin", 1))
	require.NoError(t, err)
	pending, err := db.GetQueries().CreateUserAsFirstAdmin(ctx,
		pendingUserParams("pending-reactivate", "pending-reactivate@example.com", "Pending"))
	require.NoError(t, err)

	req := buildReactivateRequest(pending.ID)
	req = withAdminContext(req, admin.ID)
	rec := httptest.NewRecorder()
	h.handleUserReactivate(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code,
		"a pending user must not be reactivated through this route (body %q)", rec.Body.String())

	post, err := db.GetQueries().GetUserByID(ctx, pending.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(0), post.IsActive.Int64, "the pending user must stay pending")
	assert.False(t, post.DeactivatedAt.Valid)
}

// TestHandleUserReactivate_ReactivatesDeactivatedUser keeps the happy
// path: a user an admin deactivated comes back.
func TestHandleUserReactivate_ReactivatesDeactivatedUser(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, _ := newApprovalHandler(t, db)
	ctx := context.Background()

	admin, err := db.GetQueries().CreateActiveUser(ctx,
		activeUserParams("admin-reactivate-ok", "admin-reactivate-ok@example.com", "Admin", 1))
	require.NoError(t, err)
	deactivated, err := db.GetQueries().CreateActiveUser(ctx,
		activeUserParams("deactivated-reactivate", "deactivated-reactivate@example.com", "Deactivated", 0))
	require.NoError(t, err)
	_, err = db.GetQueries().DeactivateUserUnlessLastAdmin(ctx, deactivated.ID)
	require.NoError(t, err)

	req := buildReactivateRequest(deactivated.ID)
	req = withAdminContext(req, admin.ID)
	rec := httptest.NewRecorder()
	h.handleUserReactivate(rec, req)

	require.Equal(t, http.StatusSeeOther, rec.Code,
		"reactivating a deactivated user must redirect (body %q)", rec.Body.String())

	post, err := db.GetQueries().GetUserByID(ctx, deactivated.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), post.IsActive.Int64)
	assert.False(t, post.DeactivatedAt.Valid)
}

// TestHandleUserApprove_CreatesTheMemberRowWhenTheSignInWasRefused
// pins that an approved account always has a team member row.
//
// A sign-up whose display name matched a member on the team was
// refused, so no member row was written for that address. The
// account was still there for the admin to approve — and the approval
// only flipped a flag, so the person ended up approved, on no rota,
// and refused again on their next sign-in.
//
// The admin has seen the pending card and decided, so the approval
// writes the row.
func TestHandleUserApprove_CreatesTheMemberRowWhenTheSignInWasRefused(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, _ := newApprovalHandler(t, db)
	ctx := context.Background()

	admin, err := db.GetQueries().CreateActiveUser(ctx,
		activeUserParams("admin-approve-missing", "admin-approve-missing@example.com", "Admin", 1))
	require.NoError(t, err)

	// A pending account whose sign-in was refused: no member row.
	pending, err := db.GetQueries().CreateUserAsFirstAdmin(ctx,
		pendingUserParams("pending-no-member", "pending-no-member@example.com", "Ann"))
	require.NoError(t, err)

	_, err = db.GetMemberByEmail(ctx, "pending-no-member@example.com")
	require.ErrorIs(t, err, sql.ErrNoRows, "the fixture must have no member row")

	req := buildApproveRequest(pending.ID)
	req = withAdminContext(req, admin.ID)
	rec := httptest.NewRecorder()
	h.handleUserApprove(rec, req)

	require.Equal(t, http.StatusSeeOther, rec.Code,
		"the approval must succeed (body %q)", rec.Body.String())

	member, err := db.GetMemberByEmail(ctx, "pending-no-member@example.com")
	require.NoError(t, err, "the approval must write the member row")
	assert.Equal(t, "Ann", member.Name)
	assert.True(t, member.IsActive, "the approved member is on the rota")
}

// buildReactivateRequest builds the POST request that
// handleUserReactivate expects: the userID wired into chi's route
// context so chi.URLParam resolves it.
func buildReactivateRequest(userID string) *http.Request {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/team/users/"+userID+"/reactivate", nil)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", userID)
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))
}
