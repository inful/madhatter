package rota

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEnsureSchedule_ConcurrentCallsDoNotFail pins the behavior when
// two people open the dashboard at the same moment. Both schedulers
// see the same gap in the rota and both try to write the same day; the
// table holds one original and one cover per day, so the second write
// collides. The loser must not fail the request — the day is already
// assigned and that is the correct outcome.
func TestEnsureSchedule_ConcurrentCallsDoNotFail(t *testing.T) {
	db, cleanup := setupFileTestDB(t)
	defer cleanup()

	ctx := context.Background()
	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	sm := NewScheduleMaintenance(db)

	const runs = 4
	errs := make([]error, runs)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = sm.EnsureSchedule(ctx)
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		require.NoError(t, err, "concurrent EnsureSchedule #%d must not fail", i)
	}

	// One original per day: the day can only be on the rota once.
	today := time.Now().UTC()
	assignments, err := db.GetAssignmentsByDateRange(ctx,
		today.Format("2006-01-02"), today.AddDate(0, 0, scheduleDaysAhead).Format("2006-01-02"))
	require.NoError(t, err)

	seen := make(map[string]int, len(assignments))
	for _, assignment := range assignments {
		seen[assignment.Date+"|cover="+boolKey(assignment.IsCover)]++
	}
	for key, count := range seen {
		assert.Equal(t, 1, count, "day %s must be on the rota exactly once", key)
	}
}

// setupFileTestDB is the file-backed twin of setupTestDB. The
// in-memory form hands every pooled connection its own empty database,
// so a test that runs two queries at once sees "no such table"; these
// tests are about concurrency, so they need a real file.
func setupFileTestDB(t *testing.T) (*database.DB, func()) {
	t.Helper()
	db, err := database.New(t.TempDir() + "/rota_concurrent_test.db")
	require.NoError(t, err)
	return db, func() { _ = db.Close() }
}

func boolKey(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// TestAssignCoversForActiveLeaves_ConcurrentPassesDoNotRace pins the
// cover rotation. The pass keeps its rotation cursor in the Engine,
// and the Engine is shared by every request, so two passes walking the
// same leave set at the same time read and write one cursor. The
// outcome must not depend on which pass wins.
//
// Run with -race: the cursor is unsynchronised shared state.
func TestAssignCoversForActiveLeaves_ConcurrentPassesDoNotRace(t *testing.T) {
	db, cleanup := setupFileTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)

	first := testutil.NextBusinessDay(time.Now().UTC())
	engine := NewEngine(db)

	// The rota first: a cover can only be assigned for a day that
	// already has somebody on duty — and it can only be assigned for
	// the day the member on leave is on duty.
	require.NoError(t, engine.GenerateSchedule(ctx, first, first.AddDate(0, 0, 6)))

	rows, err := db.GetAssignmentsByDateRange(ctx,
		first.Format("2006-01-02"), first.AddDate(0, 0, 6).Format("2006-01-02"))
	require.NoError(t, err)
	aliceDays := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.MemberID == aliceID && !row.IsCover {
			aliceDays = append(aliceDays, row.Date)
		}
	}
	require.GreaterOrEqual(t, len(aliceDays), 2, "Alice must be on duty on at least two days")

	// Two leaves on different days, so the pass walks the cursor more
	// than once.
	for _, day := range aliceDays[:2] {
		_, err = db.CreateLeaveRecord(ctx, aliceID, day, day, database.LeaveTypeLeave)
		require.NoError(t, err)
	}

	const passes = 4
	errs := make([]error, passes)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = engine.AssignCoversForActiveLeaves(ctx)
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		require.NoError(t, err, "concurrent cover pass #%d must not fail", i)
	}

	// One cover per leave day, and the cover is not Alice (she is the
	// one on leave).
	for _, day := range aliceDays[:2] {
		rows, err := db.GetAssignmentsByDate(ctx, day)
		require.NoError(t, err)
		covers := 0
		for _, row := range rows {
			if row.IsCover {
				covers++
				assert.NotEqual(t, aliceID, row.MemberID, "the cover on %s must not be the person on leave", day)
			}
		}
		assert.Equal(t, 1, covers, "day %s must have exactly one cover", day)
	}
}

// TestReconcileCovers_RemovesOrphanCover pins the cleanup of a cover
// whose original assignment is gone. The original row is deleted with
// ON DELETE SET NULL, so the cover survives with no parent; nobody
// can match it to a leave any more, and the day looks staffed when it
// is not.
func TestReconcileCovers_RemovesOrphanCover(t *testing.T) {
	db, cleanup := setupFileTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	day := testutil.NextBusinessDay(time.Now().UTC()).Format("2006-01-02")
	_, err = db.CreateRotaAssignment(ctx, day, aliceID, false, nil)
	require.NoError(t, err)
	// A cover with no original: the parent row was deleted.
	_, err = db.CreateRotaAssignment(ctx, day, bobID, true, nil)
	require.NoError(t, err)

	sm := NewScheduleMaintenance(db)
	start, err := time.Parse("2006-01-02", day)
	require.NoError(t, err)
	require.NoError(t, sm.reconcileCoversForDateRange(ctx, start, start))

	rows, err := db.GetAssignmentsByDate(ctx, day)
	require.NoError(t, err)
	for _, row := range rows {
		assert.False(t, row.IsCover, "the orphan cover on %s must be removed", day)
	}
}

// TestEnsureSchedule_UsesTheUTCDay pins the day the rota starts on.
// The rest of the app — the WFH service, the calendar feeds, the
// database's own date('now') — works in UTC. On a server in a
// timezone ahead of UTC the local date and the UTC date differ for
// part of every day, and the rota would then schedule a different day
// from the leave rules.
func TestEnsureSchedule_UsesTheUTCDay(t *testing.T) {
	originalLocal := time.Local
	t.Cleanup(func() { time.Local = originalLocal })
	time.Local = time.FixedZone("UTC-5", -5*60*60)

	synctest.Test(t, func(t *testing.T) {
		// 21:30 on Monday the 3rd in UTC-5 is 02:30 on Tuesday the
		// 4th in UTC, so the two days disagree.
		testutil.PinClock(t, time.Date(2000, 1, 3, 21, 30, 0, 0, time.Local))

		db, cleanup := setupTestDB(t)
		defer cleanup()

		ctx := context.Background()
		_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
		require.NoError(t, err)
		_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
		require.NoError(t, err)

		sm := NewScheduleMaintenance(db)
		_, err = sm.EnsureSchedule(ctx)
		require.NoError(t, err)

		assignments, err := db.GetAssignmentsByDateRange(ctx, "2000-01-01", "2000-01-20")
		require.NoError(t, err)
		require.NotEmpty(t, assignments, "the window must be filled")
		assert.Equal(t, "2000-01-04", assignments[0].Date,
			"the rota must start on the UTC day, not the server's local day")
	})
}
