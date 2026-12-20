package web

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/require"
)

// TestHandleUserAdminUpdate_ConcurrentDemotionsKeepAnAdmin pins the
// last-admin guard as ONE statement.
//
// Two admins who click "Remove Admin" on each other at the same
// moment both read "two admins left" and both write: a guard that
// counts the admins and a write that demotes one are two statements,
// and nothing serializes them. The installation is then left with no
// administrator — and CreateUserAsFirstAdmin hands is_admin=1 AND
// is_active=1 to the next person who completes the OAuth flow.
//
// The guard and the write must be the same statement, so SQLite's
// single writer serializes them: the first demotion commits and the
// second one sees that write and is refused.
//
// The race is driven over several rounds because a guard that reads
// and writes separately loses it only when both reads land before
// either write. The rounds make that RED state reliable; the
// single-statement guard cannot lose the race in any of them.
func TestHandleUserAdminUpdate_ConcurrentDemotionsKeepAnAdmin(t *testing.T) {
	// A file-backed database: the in-memory form hands every pooled
	// connection its own empty database, and this test runs two
	// requests at once.
	db, err := database.New(t.TempDir() + "/team_admin_race.db")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	ctx := context.Background()
	adminA := createActiveTestUser(t, db, true)
	adminB := createActiveTestUser(t, db, true)

	const rounds = 50
	for round := range rounds {
		start := make(chan struct{})
		var wg sync.WaitGroup

		// A demotes B, B demotes A: the same moment, both ways.
		demote := func(requester, target string) {
			defer wg.Done()
			req := buildAdminUpdateRequest(target, "0")
			req = withAdminContext(req, requester)
			<-start
			h.handleUserAdminUpdate(httptest.NewRecorder(), req)
		}

		wg.Add(2)
		go demote(adminA, adminB)
		go demote(adminB, adminA)
		close(start)
		wg.Wait()

		count, err := db.GetQueries().CountAdmins(ctx)
		require.NoError(t, err)
		require.GreaterOrEqual(t, count, int64(1),
			"round %d: the installation must keep an administrator", round)

		// Reset for the next round: both admins again.
		for _, id := range []string{adminA, adminB} {
			err := db.GetQueries().UpdateUser(ctx, sqlc.UpdateUserParams{
				Name:     "Admin",
				IsAdmin:  sql.NullInt64{Int64: 1, Valid: true},
				IsActive: sql.NullInt64{Int64: 1, Valid: true},
				ID:       id,
			})
			require.NoError(t, err)
		}
	}
}
