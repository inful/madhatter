package web

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/rota"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupApprovalTestDB is a self-contained DB for approval-flow
// tests. A file-backed DB lets us exercise the transactional
// helpers in user_admin_handlers.go (which depend on the
// *database.DB.BeginTx path, not the sqlc.Queries path).
func setupApprovalTestDB(t *testing.T) (*database.DB, func()) {
	t.Helper()
	tmpDir := t.TempDir()
	db, err := database.New(filepath.Join(tmpDir, "approval_test.db"))
	require.NoError(t, err)
	return db, func() { _ = db.Close() }
}

// newApprovalHandler wires a Handler with a real AuthManager and
// SessionManager (the approval handlers call into both). The
// notifier is left nil — the approval handlers don't fire
// notifications from this code path.
func newApprovalHandler(t *testing.T, db *database.DB) (*Handler, *auth.SessionManager) {
	t.Helper()
	sessionManager := auth.NewSessionManager(db.GetQueries(), 24*time.Hour)
	authManager := auth.NewAuthManager(nil, auth.NewUserService(db.GetQueries()), sessionManager)
	h, err := NewHandler(db, authManager, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.maintenance = rota.NewScheduleMaintenance(db)
	return h, sessionManager
}

// TestUserApprovalFlow_PendingUserCannotLogin seeds two users: a
// pending one (created via CreateUser, the production path) and an
// active admin. It then walks the full flow:
//
//  1. The pending user can be looked up but their session is
//     rejected by ValidateSession (the gate that locks pending
//     users out even if they have a cookie).
//  2. The admin sees the pending user in ListPendingUsers.
//  3. The admin approves via the ApproveUser SQL path.
//  4. After approval the pending user's session is accepted by
//     ValidateSession.
//
// This is the core invariant of the approval feature: pending
// users are stuck in a non-functional state, and approval flips
// the flag to make existing (or new) sessions valid.
func TestUserApprovalFlow_PendingUserCannotLogin(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	_, sessionManager := newApprovalHandler(t, db)
	ctx := context.Background()

	// Create the first admin (CreateUserAsFirstAdmin is the only
	// path that inserts an active user; everything else is
	// pending by default).
	adminUser, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("admin-1", "admin@example.com", "Admin One", 1))
	require.NoError(t, err)

	// Create the pending user via the production path: a row from
	// CreateUserAsFirstAdmin (the SQL the OAuth flow calls). The
	// admin above exists, so the query makes this one pending.
	pendingUser, err := db.GetQueries().CreateUserAsFirstAdmin(ctx, pendingUserParams("pending-1", "alice@example.com", "Alice"))
	require.NoError(t, err)
	require.True(t, pendingUser.IsActive.Valid)
	require.Equal(t, int64(0), pendingUser.IsActive.Int64,
		"a freshly created user must be pending (is_active = 0)")

	// Issue a session for the pending user (simulating a stale
	// cookie or a successful login before the rule change).
	pendingSession, err := sessionManager.CreateSession(ctx, pendingUser.ID)
	require.NoError(t, err)

	// ValidateSession must reject the pending user's session.
	_, err = sessionManager.ValidateSession(ctx, pendingSession)
	require.Error(t, err, "pending users must be rejected by ValidateSession")

	// Issue a session for the admin and verify it works.
	adminSession, err := sessionManager.CreateSession(ctx, adminUser.ID)
	require.NoError(t, err)
	session, err := sessionManager.ValidateSession(ctx, adminSession)
	require.NoError(t, err)
	require.Equal(t, adminUser.ID, session.UserID)

	// The pending user must show up in the admin's pending list.
	pending, err := db.GetQueries().ListPendingUsers(ctx)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.Equal(t, pendingUser.ID, pending[0].ID)

	// Approve the pending user.
	approved, err := db.GetQueries().ApproveUser(ctx, pendingUser.ID)
	require.NoError(t, err)
	require.True(t, approved.IsActive.Valid)
	require.Equal(t, int64(1), approved.IsActive.Int64)
	require.False(t, approved.DeactivatedAt.Valid, "approving clears deactivated_at")

	// Now the pending user's existing session is valid.
	session, err = sessionManager.ValidateSession(ctx, pendingSession)
	require.NoError(t, err, "after approval the user's session must be accepted")
	require.Equal(t, pendingUser.ID, session.UserID)
}

// TestUserApprovalFlow_DenyRemovesUserAndInvalidatesSession exercises
// the deny path: the user row is deleted in a transaction with
// their sessions and OAuth tokens, and any pre-existing session
// becomes invalid (because GetSessionByToken no longer joins to a
// user).
func TestUserApprovalFlow_DenyRemovesUserAndInvalidatesSession(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	_, sessionManager := newApprovalHandler(t, db)
	ctx := context.Background()

	adminUser, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("admin-2", "admin@example.com", "Admin", 1))
	require.NoError(t, err)
	pendingUser, err := db.GetQueries().CreateUserAsFirstAdmin(ctx, pendingUserParams("pending-2", "bob@example.com", "Bob"))
	require.NoError(t, err)

	// Issue a session for the pending user.
	session, err := sessionManager.CreateSession(ctx, pendingUser.ID)
	require.NoError(t, err)
	_, err = sessionManager.ValidateSession(ctx, session)
	require.Error(t, err, "pending user must not be able to use their session")

	// Deny via the production SQL path: the team-page handler
	// composes these three deletes in a transaction (see
	// (*Handler).denyPendingUser in user_admin_handlers.go). We
	// exercise the same SQL here.
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	q := db.GetQueries().WithTx(tx)
	require.NoError(t, q.DeleteUserSessions(ctx, pendingUser.ID))
	require.NoError(t, q.DeleteUser(ctx, pendingUser.ID))
	require.NoError(t, tx.Commit())

	// The user row is gone.
	_, err = db.GetQueries().GetUserByID(ctx, pendingUser.ID)
	require.Error(t, err, "denied user must be deleted")

	// The session row is gone (we deleted them in the same tx),
	// so ValidateSession returns ErrInvalidSession.
	_, err = sessionManager.ValidateSession(ctx, session)
	require.Error(t, err)

	// The admin can still log in.
	adminSession, err := sessionManager.CreateSession(ctx, adminUser.ID)
	require.NoError(t, err)
	_, err = sessionManager.ValidateSession(ctx, adminSession)
	require.NoError(t, err)
}

// TestUserApprovalFlow_TeamPage_ApproveEndpoint exercises the HTTP
// layer: the team page lists pending users, and POSTing to the
// approve endpoint moves them to active. The full page render is
// out of scope; we just verify the count and the post-approve
// state change.
func TestUserApprovalFlow_TeamPage_ApproveEndpoint(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, sessionManager := newApprovalHandler(t, db)
	ctx := context.Background()

	adminUser, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("admin-3", "admin@example.com", "Admin", 1))
	require.NoError(t, err)
	_, err = db.GetQueries().CreateUserAsFirstAdmin(ctx, pendingUserParams("pending-3", "carol@example.com", "Carol"))
	require.NoError(t, err)

	before, err := db.GetQueries().ListPendingUsers(ctx)
	require.NoError(t, err)
	require.Len(t, before, 1)

	// The handler is admin-gated; the admin must be in the request
	// context. We hand-build a session cookie and a request.
	adminSession, err := sessionManager.CreateSession(ctx, adminUser.ID)
	require.NoError(t, err)

	// Look up Carol's ID.
	pending, err := db.GetQueries().ListPendingUsers(ctx)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	carolID := pending[0].ID

	// The handler uses chi.URLParam to get the id; that requires
	// a route-mounted handler. We mount the route on a chi router
	// and call through that.
	router := chi.NewRouter()
	router.Post("/team/users/{id}/approve", h.handleUserApprove)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/team/users/"+carolID+"/approve", nil)
	req.Header.Set("Cookie", "session_token="+adminSession)
	// requireAdmin reads the user from the request context; for a
	// direct handler call (no middleware) we have to seed it.
	ctx = context.WithValue(ctx, auth.UserContextKey, &sqlc.GetSessionByTokenRow{
		UserID:  adminUser.ID,
		Email:   adminUser.Email,
		Name:    adminUser.Name,
		IsAdmin: adminUser.IsAdmin,
	})
	req = req.WithContext(ctx)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusSeeOther, rec.Code,
		"approve should redirect to /team")

	// Carol is now active.
	carol, err := db.GetQueries().GetUserByID(ctx, carolID)
	require.NoError(t, err)
	require.Equal(t, int64(1), carol.IsActive.Int64)

	after, err := db.GetQueries().ListPendingUsers(ctx)
	require.NoError(t, err)
	require.Empty(t, after)
}

// TestUserApprovalFlow_TeamPage_DeactivateReactivate covers the
// deactivate → reactivate round-trip. The user stays in the
// database but is_active flips 0 → 1 and the team member is
// deactivated/activated in lockstep.
func TestUserApprovalFlow_TeamPage_DeactivateReactivate(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	_, sessionManager := newApprovalHandler(t, db)
	ctx := context.Background()

	adminUser, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("admin-4", "admin@example.com", "Admin", 1))
	require.NoError(t, err)
	activeUser, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("active-4", "dave@example.com", "Dave", 0))
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Dave", "dave@example.com", nil)
	require.NoError(t, err)

	// Sanity: Dave is active, his team member is active.
	pre, err := db.GetQueries().GetUserByID(ctx, activeUser.ID)
	require.NoError(t, err)
	require.Equal(t, int64(1), pre.IsActive.Int64)
	require.False(t, pre.DeactivatedAt.Valid)

	// Deactivate via the SQL path (the handler composes a session
	// and team-member deactivation; the SQL is the source of truth).
	post, err := db.GetQueries().DeactivateUserUnlessLastAdmin(ctx, activeUser.ID)
	require.NoError(t, err)
	require.Equal(t, int64(0), post.IsActive.Int64)
	require.True(t, post.DeactivatedAt.Valid, "deactivation sets deactivated_at")

	// Reactivate.
	reactivated, err := db.GetQueries().ReactivateUser(ctx, activeUser.ID)
	require.NoError(t, err)
	require.Equal(t, int64(1), reactivated.IsActive.Int64)
	require.False(t, reactivated.DeactivatedAt.Valid, "reactivate clears deactivated_at")

	// The admin's session is unaffected.
	adminSession, err := sessionManager.CreateSession(ctx, adminUser.ID)
	require.NoError(t, err)
	_, err = sessionManager.ValidateSession(ctx, adminSession)
	require.NoError(t, err)
}

// TestUserApprovalFlow_NonAdminCannotApprove verifies the admin
// gate: a signed-in non-admin cannot approve, and the pending user is
// not approved.
func TestUserApprovalFlow_NonAdminCannotApprove(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, sessionManager := newApprovalHandler(t, db)
	ctx := context.Background()

	// An admin exists, so the pending user below is pending: the
	// production query makes the first user an active admin.
	_, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("admin-5", "admin-5@example.com", "Admin", 1))
	require.NoError(t, err)
	regular, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("regular-5", "eve@example.com", "Eve", 0))
	require.NoError(t, err)
	pending, err := db.GetQueries().CreateUserAsFirstAdmin(ctx, pendingUserParams("pending-5", "frank@example.com", "Frank"))
	require.NoError(t, err)

	regularSession, err := sessionManager.CreateSession(ctx, regular.ID)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/team/users/"+pending.ID+"/approve", nil)
	req.Header.Set("Cookie", "session_token="+regularSession)
	req = withRegularContext(req, regular.ID)
	h.handleUserApprove(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code,
		"a non-admin must not approve, got status %d body %q", rec.Code, rec.Body.String())

	// Frank is still pending.
	post, err := db.GetQueries().GetUserByID(ctx, pending.ID)
	require.NoError(t, err)
	require.Equal(t, int64(0), post.IsActive.Int64)
}

// TestUserApprovalFlow_MissingSessionIsUnauthorized pins the
// contract: a missing session is a hard 401, not a redirect to the
// login page. The approval routes are behind the auth middleware,
// and the handler refuses on its own so a future route move cannot
// drop the check.
func TestUserApprovalFlow_MissingSessionIsUnauthorized(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, _ := newApprovalHandler(t, db)
	ctx := context.Background()

	// An admin exists, so the pending user below is pending: the
	// production query makes the first user an active admin.
	_, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("admin-noauth", "admin-noauth@example.com", "Admin", 1))
	require.NoError(t, err)
	pending, err := db.GetQueries().CreateUserAsFirstAdmin(ctx, pendingUserParams("pending-noauth", "noauth@example.com", "NoAuth"))
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/team/users/"+pending.ID+"/approve", nil)
	h.handleUserApprove(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code,
		"a missing session must be a 401, got status %d body %q", rec.Code, rec.Body.String())

	post, err := db.GetQueries().GetUserByID(ctx, pending.ID)
	require.NoError(t, err)
	require.Equal(t, int64(0), post.IsActive.Int64, "the pending user must stay pending")
}

// TestHandleUserDeny_DoesNotDeactivateAnActiveMember pins that
// denying a duplicate sign-up does not take a colleague off the rota.
//
// The sign-in path adopts a sign-up onto the member row already on
// file, and the account's address moves onto the member's. The admin
// then sees two accounts for one person and denies the pending one as
// a duplicate. The deny path looked the member up by that address and
// deactivated it — the colleague's row, not the sign-up's.
func TestHandleUserDeny_DoesNotDeactivateAnActiveMember(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, _ := newApprovalHandler(t, db)
	ctx := context.Background()

	// The colleague the admin added.
	_, err := db.AddTeamMember(ctx, "Ann", "ann@corp.example", nil)
	require.NoError(t, err)

	admin, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("admin-deny-active", "admin-deny-active@example.com", "Admin", 1))
	require.NoError(t, err)

	// A pending sign-up that was adopted onto that member: its
	// account carries the member's address.
	pending, err := db.GetQueries().CreateUserAsFirstAdmin(ctx, pendingUserParams("pending-ann", "ann@corp.example", "Ann"))
	require.NoError(t, err)

	req := buildDenyRequest(pending.ID)
	req = withAdminContext(req, admin.ID)
	rec := httptest.NewRecorder()
	h.handleUserDeny(rec, req)

	require.Equal(t, http.StatusSeeOther, rec.Code, "body=%s", rec.Body.String())

	member, err := db.GetMemberByEmail(ctx, "ann@corp.example")
	require.NoError(t, err)
	assert.True(t, member.IsActive,
		"denying a duplicate sign-up must not deactivate the colleague")
}

// TestHandleUserApprove_RefusesDeactivatedUser pins that approve is
// not a second way back in: a deactivated user comes back through
// /reactivate.
func TestHandleUserApprove_RefusesDeactivatedUser(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, _ := newApprovalHandler(t, db)
	ctx := context.Background()

	admin, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("admin-approve-deactivated", "admin-approve-deactivated@example.com", "Admin", 1))
	require.NoError(t, err)
	deactivated, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("deactivated-approve", "deactivated-approve@example.com", "Deactivated", 0))
	require.NoError(t, err)
	_, err = db.GetQueries().DeactivateUserUnlessLastAdmin(ctx, deactivated.ID)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := buildApproveRequest(deactivated.ID)
	req = withAdminContext(req, admin.ID)
	h.handleUserApprove(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code,
		"approving a deactivated user must be refused (body %q)", rec.Body.String())
	assert.Contains(t, rec.Body.String(), "deactivated users are reactivated")

	post, err := db.GetQueries().GetUserByID(ctx, deactivated.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(0), post.IsActive.Int64)
	assert.True(t, post.DeactivatedAt.Valid, "the audit trail must survive")
}

// buildApproveRequest builds the POST request that
// handleUserApprove expects: empty body, the userID wired into
// chi's route context so chi.URLParam resolves it. Tests that need
// an admin context chain withAdminContext on top.
func buildApproveRequest(userID string) *http.Request {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/team/users/"+userID+"/approve", nil)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", userID)
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))
}

// buildDeactivateRequest builds the POST request that
// handleUserDeactivate expects: empty body, the userID wired into
// chi's route context so chi.URLParam resolves it. Tests that need
// an admin context chain withAdminContext on top.
func buildDeactivateRequest(userID string) *http.Request {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/team/users/"+userID+"/deactivate", nil)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", userID)
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))
}

// buildDenyRequest builds the POST request that handleUserDeny
// expects: the userID wired into chi's route context so
// chi.URLParam resolves it.
func buildDenyRequest(userID string) *http.Request {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/team/users/"+userID+"/deny", nil)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", userID)
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))
}

// TestHandleUserDeny_RefusesActiveAdmin pins the rule the deny path
// follows: only a pending user may be denied at all. An active admin
// is deactivated, not deleted — the deactivate handler carries the
// last-admin guard, and denying deletes the row, which would drop
// their admin flag and re-arm the bootstrap.
func TestHandleUserDeny_RefusesActiveAdmin(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, _ := newApprovalHandler(t, db)
	ctx := context.Background()

	soloAdmin, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("solo-admin-deny", "solo-deny@example.com", "Solo", 1))
	require.NoError(t, err)

	req := buildDenyRequest(soloAdmin.ID)
	req = withAdminContext(req, soloAdmin.ID)
	rec := httptest.NewRecorder()
	h.handleUserDeny(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code,
		"an active admin must not be deny-able (body %q)", rec.Body.String())

	// The row must survive: a deleted admin is a deleted
	// administrator.
	post, err := db.GetQueries().GetUserByID(ctx, soloAdmin.ID)
	require.NoError(t, err, "the admin's row must not be deleted")
	assert.Equal(t, int64(1), post.IsActive.Int64)
	assert.Equal(t, int64(1), post.IsAdmin.Int64)

	admins, err := db.GetQueries().CountAdmins(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), admins, "an active admin must remain")
}

// TestHandleUserDeny_RefusesActiveUser pins the other half of the
// rule: deny is the action for a *pending* user. An active user is
// deactivated, not deleted, so the deny path must refuse them —
// deleting a colleague's row would also drop their admin flag and
// re-arm the bootstrap.
func TestHandleUserDeny_RefusesActiveUser(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, _ := newApprovalHandler(t, db)
	ctx := context.Background()

	admin, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("admin-deny-1", "admin-deny-1@example.com", "Admin", 1))
	require.NoError(t, err)
	active, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("active-deny-1", "active-deny-1@example.com", "Active", 0))
	require.NoError(t, err)

	req := buildDenyRequest(active.ID)
	req = withAdminContext(req, admin.ID)
	rec := httptest.NewRecorder()
	h.handleUserDeny(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code,
		"denying an active user must be refused (body %q)", rec.Body.String())

	post, err := db.GetQueries().GetUserByID(ctx, active.ID)
	require.NoError(t, err, "the active user's row must not be deleted")
	assert.Equal(t, int64(1), post.IsActive.Int64)
}

// TestHandleUserDeny_DeletesPendingUser keeps the happy path: a
// pending user is denied, their row is gone, and the admin stays.
func TestHandleUserDeny_DeletesPendingUser(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, _ := newApprovalHandler(t, db)
	ctx := context.Background()

	admin, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("admin-deny-2", "admin-deny-2@example.com", "Admin", 1))
	require.NoError(t, err)
	pending, err := db.GetQueries().CreateUserAsFirstAdmin(ctx, pendingUserParams("pending-deny-2", "pending-deny-2@example.com", "Pending"))
	require.NoError(t, err)

	req := buildDenyRequest(pending.ID)
	req = withAdminContext(req, admin.ID)
	rec := httptest.NewRecorder()
	h.handleUserDeny(rec, req)

	require.Equal(t, http.StatusSeeOther, rec.Code,
		"denying a pending user must redirect (body %q)", rec.Body.String())

	_, err = db.GetQueries().GetUserByID(ctx, pending.ID)
	require.Error(t, err, "the pending user's row must be deleted")
}

// TestHandleUserDeactivate_PermitsNonAdmin locks in the contract that
// deactivating a non-admin user is always allowed. The last-admin
// guard fires only for the only remaining admin — ordinary users
// must be deactivate-able so the team roster can be pruned.
func TestHandleUserDeactivate_PermitsNonAdmin(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, _ := newApprovalHandler(t, db)
	ctx := context.Background()

	admin, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("admin-d-1", "admin-d-1@example.com", "Admin One", 1))
	require.NoError(t, err)
	nonAdmin, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("regular-d-1", "regular-d-1@example.com", "Regular", 0))
	require.NoError(t, err)

	req := buildDeactivateRequest(nonAdmin.ID)
	req = withAdminContext(req, admin.ID)
	rec := httptest.NewRecorder()
	h.handleUserDeactivate(rec, req)

	require.Equal(t, http.StatusSeeOther, rec.Code, "non-admin deactivation must redirect (got status %d body %q)", rec.Code, rec.Body.String())

	post, err := db.GetQueries().GetUserByID(ctx, nonAdmin.ID)
	require.NoError(t, err)
	require.Equal(t, int64(0), post.IsActive.Int64, "deactivation must flip is_active")
	require.True(t, post.DeactivatedAt.Valid, "deactivation must set deactivated_at")
}

// TestHandleUserDeactivate_PermitsAdminWhenOtherAdminExists asserts
// that one admin can be deactivated as long as another active
// admin remains to manage the system.
func TestHandleUserDeactivate_PermitsAdminWhenOtherAdminExists(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, _ := newApprovalHandler(t, db)
	ctx := context.Background()

	adminA, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("admin-d-2a", "admin-d-2a@example.com", "Admin A", 1))
	require.NoError(t, err)
	adminB, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("admin-d-2b", "admin-d-2b@example.com", "Admin B", 1))
	require.NoError(t, err)

	req := buildDeactivateRequest(adminA.ID)
	req = withAdminContext(req, adminB.ID) // adminB performs the action
	rec := httptest.NewRecorder()
	h.handleUserDeactivate(rec, req)

	require.Equal(t, http.StatusSeeOther, rec.Code)

	post, err := db.GetQueries().GetUserByID(ctx, adminA.ID)
	require.NoError(t, err)
	require.Equal(t, int64(0), post.IsActive.Int64, "adminA should have been deactivated")
	require.True(t, post.DeactivatedAt.Valid)
}

// TestHandleUserDeactivate_RefusesLastAdmin asserts the last-admin
// invariant: an admin cannot deactivate themselves (or the only
// other admin) when no other active admin exists.
func TestHandleUserDeactivate_RefusesLastAdmin(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, _ := newApprovalHandler(t, db)
	ctx := context.Background()

	soloAdmin, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("solo-admin-d", "solo@example.com", "Solo", 1))
	require.NoError(t, err)

	req := buildDeactivateRequest(soloAdmin.ID)
	req = withAdminContext(req, soloAdmin.ID)
	rec := httptest.NewRecorder()
	h.handleUserDeactivate(rec, req)

	require.Equal(t, http.StatusForbidden, rec.Code, "the only admin must not be deactivate-able")
	assert.Contains(t, rec.Body.String(), "refusing to deactivate the last admin")

	post, err := db.GetQueries().GetUserByID(ctx, soloAdmin.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), post.IsActive.Int64, "the only admin must remain active")
	assert.False(t, post.DeactivatedAt.Valid, "the only admin must not have been deactivated")
}

// TestUserApprovalFlow_ApproveActivatesTheTeamMember pins the other
// half of the approval flow: approving a user must put them on the
// rota.
//
// The OAuth callback creates the team member row for a pending sign-up
// with is_active = 0, so the member is invisible to the rota until an
// admin approves. Without the activation in the approve handler the
// approved user would be an active *user* with an inactive *member* —
// able to log in, but never on the rota.
func TestUserApprovalFlow_ApproveActivatesTheTeamMember(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, sessionManager := newApprovalHandler(t, db)
	ctx := context.Background()

	adminUser, err := db.GetQueries().CreateActiveUser(ctx, activeUserParams("admin-m-1", "admin-m-1@example.com", "Admin", 1))
	require.NoError(t, err)
	pendingUser, err := db.GetQueries().CreateUserAsFirstAdmin(ctx, pendingUserParams("pending-m-1", "gina@example.com", "Gina"))
	require.NoError(t, err)

	// The pending sign-up's team member row: present, but not active.
	userService := auth.NewUserService(db.GetQueries())
	require.NoError(t, userService.EnsureTeamMember(ctx, &pendingUser, &auth.UserInfo{
		ID:    "provider-m-1",
		Email: "gina@example.com",
		Name:  "Gina",
	}, false))

	member, err := db.GetMemberByEmail(ctx, "gina@example.com")
	require.NoError(t, err)
	require.False(t, member.IsActive, "a pending sign-up's member is not active")

	active, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	require.Empty(t, active, "a pending sign-up is not on the rota")

	// The admin approves.
	adminSession, err := sessionManager.CreateSession(ctx, adminUser.ID)
	require.NoError(t, err)

	router := chi.NewRouter()
	router.Post("/team/users/{id}/approve", h.handleUserApprove)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/team/users/"+pendingUser.ID+"/approve", nil)
	req.Header.Set("Cookie", "session_token="+adminSession)
	req = req.WithContext(context.WithValue(ctx, auth.UserContextKey, &sqlc.GetSessionByTokenRow{
		UserID:  adminUser.ID,
		Email:   adminUser.Email,
		Name:    adminUser.Name,
		IsAdmin: adminUser.IsAdmin,
	}))
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusSeeOther, rec.Code, "approve should redirect to /team")

	// The member is active now — the approved user is on the rota.
	member, err = db.GetMemberByEmail(ctx, "gina@example.com")
	require.NoError(t, err)
	assert.True(t, member.IsActive, "an approved user's team member must be active")

	active, err = db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	assert.Len(t, active, 1, "the approved user is on the rota")
}

// activeUserParams builds the sqlc.CreateActiveUserParams for a
// test user. id/email/name are free-form; isAdmin is a NullInt64
// (the field signature is required by sqlc).
func activeUserParams(id, email, name string, isAdmin int) sqlc.CreateActiveUserParams {
	return sqlc.CreateActiveUserParams{
		ID:         id,
		Email:      email,
		Name:       name,
		Provider:   "fake",
		ProviderID: id,
		IsAdmin:    sql.NullInt64{Int64: int64(isAdmin), Valid: true},
	}
}

// pendingUserParams builds the sqlc.CreateUserAsFirstAdminParams for
// a pending user.
//
// The query is the production one: it makes the FIRST user an active
// admin and everybody else pending, so the fixture needs an admin to
// exist before the pending user is created — that is the state
// production is in after the first sign-in.
func pendingUserParams(id, email, name string) sqlc.CreateUserAsFirstAdminParams {
	return sqlc.CreateUserAsFirstAdminParams{
		ID:         id,
		Email:      email,
		Name:       name,
		Provider:   "fake",
		ProviderID: id,
	}
}
