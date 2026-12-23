package web

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/require"
)

// logCapture collects the slog records a handler writes, so a test can
// assert that a failure was reported to the operator.
type logCapture struct {
	mu      sync.Mutex
	records []slog.Record
}

func (c *logCapture) Enabled(context.Context, slog.Level) bool { return true }

func (c *logCapture) Handle(_ context.Context, r slog.Record) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records = append(c.records, r.Clone())
	return nil
}

func (c *logCapture) WithAttrs([]slog.Attr) slog.Handler { return c }

func (c *logCapture) WithGroup(string) slog.Handler { return c }

// messages returns the messages of the captured records.
func (c *logCapture) messages() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.records))
	for i := range c.records {
		out = append(out, c.records[i].Message)
	}
	return out
}

// captureLogs makes the slog default logger write into the returned
// capture for the duration of the test.
func captureLogs(t *testing.T) *logCapture {
	t.Helper()
	capture := &logCapture{}
	previous := slog.Default()
	slog.SetDefault(slog.New(capture))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return capture
}

// TestUserAdminHandlers_LogTheMemberDeactivationFailure pins the
// operator's visibility on the three paths that deactivate (or
// reactivate) the team member behind a login.
//
// The deactivation of the member is best-effort — the login is
// already deactivated — but the error used to be dropped on the floor
// with `_ =`. A member who stays on the rota after their login was
// deactivated is exactly the case an operator needs to see in the
// log, so the failure is reported like the approval path does.
func TestUserAdminHandlers_LogTheMemberDeactivationFailure(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, _ := newApprovalHandler(t, db)

	admin, err := db.GetQueries().CreateActiveUser(ctx,
		activeUserParams("admin-logging", "admin-logging@example.com", "Admin", 1))
	require.NoError(t, err)

	t.Run("deactivate", func(t *testing.T) {
		target, err := db.GetQueries().CreateActiveUser(ctx,
			activeUserParams("user-deactivate", "user-deactivate@example.com", "Target", 0))
		require.NoError(t, err)
		_, err = db.AddTeamMember(ctx, "Target", "user-deactivate@example.com", nil)
		require.NoError(t, err)
		// The trigger makes every write to team_members fail, so the
		// member stays on the rota while the login is deactivated.
		blockTeamMemberWrites(ctx, t, db, "block_team_member_update_deactivate")

		capture := captureLogs(t)

		req := buildDeactivateRequest(target.ID) //nolint:contextcheck // httptest fixture, not a real context
		req = withAdminContext(req, admin.ID)
		rec := httptest.NewRecorder()
		h.handleUserDeactivate(rec, req)

		require.Equal(t, http.StatusSeeOther, rec.Code,
			"the login is deactivated even when the member write fails")
		member, err := db.GetMemberByEmail(ctx, "user-deactivate@example.com")
		require.NoError(t, err)
		require.True(t, member.IsActive,
			"the refused write must have left the member on the rota")
		requireLogged(t, capture, "deactivate the user's team member")
	})

	t.Run("reactivate", func(t *testing.T) {
		target, err := db.GetQueries().CreateActiveUser(ctx,
			activeUserParams("user-reactivate", "user-reactivate@example.com", "Target", 0))
		require.NoError(t, err)
		_, err = db.GetQueries().DeactivateUserUnlessLastAdmin(ctx, target.ID)
		require.NoError(t, err)
		memberID, err := db.AddTeamMember(ctx, "Target", "user-reactivate@example.com", nil)
		require.NoError(t, err)
		// The member is inactive before the write is blocked: the
		// reactivate is what would put them back on the rota. The
		// previous subtest's trigger has to go first — it refuses
		// this write too.
		dropTeamMemberWrites(ctx, t, db, "block_team_member_update_deactivate")
		require.NoError(t, db.GetQueries().DeactivateTeamMember(ctx, memberID))
		blockTeamMemberWrites(ctx, t, db, "block_team_member_update_reactivate")

		capture := captureLogs(t)

		req := buildReactivateRequest(target.ID) //nolint:contextcheck // httptest fixture, not a real context
		req = withAdminContext(req, admin.ID)
		rec := httptest.NewRecorder()
		h.handleUserReactivate(rec, req)

		require.Equal(t, http.StatusSeeOther, rec.Code,
			"the login is reactivated even when the member write fails")
		member, err := db.GetMemberByEmail(ctx, "user-reactivate@example.com")
		require.NoError(t, err)
		require.False(t, member.IsActive,
			"the refused write must have left the member inactive")
		requireLogged(t, capture, "reactivate the user's team member")
	})

	t.Run("deny", func(t *testing.T) {
		pending, err := db.GetQueries().CreateUserAsFirstAdmin(ctx,
			pendingUserParams("user-deny-log", "user-deny-log@example.com", "Pending"))
		require.NoError(t, err)
		// The member row of a sign-up is pending. An ACTIVE row is a
		// colleague's: denying a duplicate sign-up must not take them
		// off the rota, so the deny path leaves it alone.
		_, err = db.GetQueries().AddPendingTeamMember(ctx, sqlc.AddPendingTeamMemberParams{
			ID:    "member-deny-log",
			Name:  "Pending",
			Email: "user-deny-log@example.com",
		})
		require.NoError(t, err)
		blockTeamMemberWrites(ctx, t, db, "block_team_member_update_deny")

		capture := captureLogs(t)

		req := buildDenyRequest(pending.ID) //nolint:contextcheck // httptest fixture, not a real context
		req = withAdminContext(req, admin.ID)
		rec := httptest.NewRecorder()
		h.handleUserDeny(rec, req)

		require.Equal(t, http.StatusSeeOther, rec.Code,
			"the pending login is denied even when the member write fails")
		requireLogged(t, capture, "deactivate the user's team member")
	})
}

// blockTeamMemberWrites installs a trigger that refuses every write
// to team_members, so the handler's member write fails and the
// failure has to be reported.
func blockTeamMemberWrites(ctx context.Context, t *testing.T, db *database.DB, name string) {
	t.Helper()
	_, err := db.ExecContext(ctx, `
CREATE TRIGGER `+name+`
BEFORE UPDATE ON team_members
BEGIN
    SELECT RAISE(ABORT, 'team member write refused');
END`)
	require.NoError(t, err)
}

// dropTeamMemberWrites removes the trigger blockTeamMemberWrites
// installed, so a fixture can write to team_members again.
func dropTeamMemberWrites(ctx context.Context, t *testing.T, db *database.DB, name string) {
	t.Helper()
	_, err := db.ExecContext(ctx, `DROP TRIGGER IF EXISTS `+name)
	require.NoError(t, err)
}

// requireLogged asserts that the capture holds an error record whose
// message contains the wanted fragment.
func requireLogged(t *testing.T, capture *logCapture, fragment string) {
	t.Helper()
	for _, message := range capture.messages() {
		if strings.Contains(message, fragment) {
			return
		}
	}
	require.Fail(t, "the failure was not logged", "no log record mentions %q; got %v",
		fragment, capture.messages())
}
