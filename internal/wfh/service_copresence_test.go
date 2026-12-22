package wfh

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBackfillCoPresence_PrunesRowsOlderThanRetention pins the
// documented retention (WFH_COPRESENCE_RETENTION_DAYS). The backfill
// writes C(n,2) pairs per working day and nothing deleted them, so
// the table grew forever — a 5-person team writes about 2,600 rows a
// year. The prune runs where the backfill runs, so the retention is
// real instead of only shrinking the backfill window.
func TestBackfillCoPresence_PrunesRowsOlderThanRetention(t *testing.T) {
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	ctx := context.Background()
	alice := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	bob := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")

	cfg := pickerTestConfig()
	svc := NewService(db, cfg)

	// One row well outside the retention window, one inside it.
	tooOld := time.Now().UTC().AddDate(0, 0, -(cfg.CoPresenceRetentionDays + 10)).Format("2006-01-02")
	recent := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")
	require.NoError(t, db.RecordWFHCoPresencePair(ctx, tooOld, alice, bob))
	require.NoError(t, db.RecordWFHCoPresencePair(ctx, recent, alice, bob))

	require.NoError(t, svc.BackfillCoPresence(ctx))

	assert.Equal(t, 0, countCoPresence(t, ctx, db, tooOld),
		"a co-presence row older than the retention must be pruned")
	assert.Equal(t, 1, countCoPresence(t, ctx, db, recent),
		"a co-presence row inside the retention must survive")
}

// TestBackfillCoPresence_PrunesEvenWhenTheWriterIsOff pins that the
// retention holds even when the co-presence writer is switched off:
// rows written before the switch are still deleted.
func TestBackfillCoPresence_PrunesEvenWhenTheWriterIsOff(t *testing.T) {
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	ctx := context.Background()
	alice := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	bob := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")

	cfg := pickerTestConfig()
	cfg.CoPresenceEnabled = false
	svc := NewService(db, cfg)

	tooOld := time.Now().UTC().AddDate(0, 0, -(cfg.CoPresenceRetentionDays + 10)).Format("2006-01-02")
	require.NoError(t, db.RecordWFHCoPresencePair(ctx, tooOld, alice, bob))

	require.NoError(t, svc.BackfillCoPresence(ctx))

	assert.Equal(t, 0, countCoPresence(t, ctx, db, tooOld),
		"the retention must hold even with the co-presence writer switched off")
}

// TestBackfillCoPresence_KeepsTheRowsItJustWrote is the other half
// of the contract: the prune must not eat the history the picker
// reads. The pairs the pass writes have to survive the pass.
func TestBackfillCoPresence_KeepsTheRowsItJustWrote(t *testing.T) {
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	ctx := context.Background()
	seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	seedPickerMember(t, ctx, db, "Bob", "bob@example.com")

	svc := NewService(db, pickerTestConfig())

	require.NoError(t, svc.BackfillCoPresence(ctx))

	rows, err := db.QueryContext(ctx, "SELECT COUNT(*) FROM wfh_co_presence")
	require.NoError(t, err)
	defer func() {
		_ = rows.Close()
	}()
	require.True(t, rows.Next())
	var count int
	require.NoError(t, rows.Scan(&count))
	assert.Positive(t, count, "the backfill must leave the pairs it wrote in place")
}

// TestWriteCoPresencePairs_DayIsAtomic pins that a day's pairs are
// written as one transaction. Before the fix every pair was its own
// auto-commit statement: a failure in the middle left the day with
// half its rows, and the next tick saw rows for that date and skipped
// the day for good — the picker scored against half a day's history.
func TestWriteCoPresencePairs_DayIsAtomic(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, pickerTestConfig())
	for _, name := range []string{"Alice", "Bob", "Carol"} {
		seedPickerMember(t, ctx, db, name, name+"@example.com")
	}

	// A past working day — the co-presence writer only writes past days.
	day := time.Now().UTC().AddDate(0, 0, -1)
	for day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
		day = day.AddDate(0, 0, -1)
	}
	dayStr := day.Format("2006-01-02")

	// The trigger fails the LAST pair of the day, so the pairs before
	// it are already written when the failure hits.
	cohort, err := svc.NewCohort(ctx, dayStr)
	require.NoError(t, err)
	ids := cohort.OnSiteIDs()
	require.Len(t, ids, 3)
	// A trigger cannot use bound variables, so the member ids go into
	// the statement as literals.
	_, err = db.ExecContext(ctx, fmt.Sprintf(`CREATE TRIGGER fail_last_pair BEFORE INSERT ON wfh_co_presence
		WHEN (NEW.member_id_a = '%s' AND NEW.member_id_b = '%s')
		  OR (NEW.member_id_a = '%s' AND NEW.member_id_b = '%s')
		BEGIN SELECT RAISE(ABORT, 'co-presence insert failed'); END;`,
		ids[1], ids[2], ids[2], ids[1]))
	require.NoError(t, err)

	_, err = svc.WriteCoPresenceForPastDate(ctx, dayStr)
	require.Error(t, err, "the failing pair must surface as an error")
	assert.Equal(t, 0, countCoPresence(t, ctx, db, dayStr),
		"a failed day must leave no rows behind, so the next tick retries it")
}

// countCoPresence returns how many co-presence rows sit on the given
// date. The package has no list helper, so the test reads the table
// directly — julianday() so the comparison is numeric whatever the
// stored format is.
func countCoPresence(t *testing.T, ctx context.Context, db *database.DB, date string) int {
	t.Helper()
	rows, err := db.QueryContext(ctx,
		"SELECT COUNT(*) FROM wfh_co_presence WHERE julianday(working_date) = julianday(?)", date)
	require.NoError(t, err)
	defer func() {
		_ = rows.Close()
	}()
	require.True(t, rows.Next())
	var count int
	require.NoError(t, rows.Scan(&count))
	return count
}

// copresenceInsertMarker installs a trigger that records every insert
// the co-presence writer attempts, and returns a function that counts
// the records for a date.
//
// The trigger fires per row, not per statement, so it cannot count
// statements — but it does show whether the writer touched a day at
// all, which is what the backfill's short-circuit is about.
func copresenceInsertMarker(t *testing.T, db *database.DB) func(date string) int {
	t.Helper()
	_, err := db.ExecContext(context.Background(),
		`CREATE TABLE IF NOT EXISTS copresence_insert_log (working_date TEXT)`)
	require.NoError(t, err)
	_, err = db.ExecContext(context.Background(),
		`CREATE TRIGGER mark_copresence_insert AFTER INSERT ON wfh_co_presence
		 BEGIN INSERT INTO copresence_insert_log (working_date) VALUES (NEW.working_date); END;`)
	require.NoError(t, err)

	return func(date string) int {
		t.Helper()
		rows, err := db.QueryContext(context.Background(),
			`SELECT COUNT(*) FROM copresence_insert_log WHERE julianday(working_date) = julianday(?)`, date)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		require.True(t, rows.Next())
		var count int
		require.NoError(t, rows.Scan(&count))
		return count
	}
}

// TestBackfillCoPresence_DayWithRowsIsNotRewritten pins the
// backfill's short-circuit: a day that already has its pairs is left
// alone. Before the fix the pass wrote one INSERT per member pair on
// every tick — all of them no-ops after the first day, but each its
// own write transaction on the single SQLite writer.
func TestBackfillCoPresence_DayWithRowsIsNotRewritten(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, pickerTestConfig())
	alice := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	bob := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
	carol := seedPickerMember(t, ctx, db, "Carol", "carol@example.com")
	_ = carol

	// The last working day (the backfill walks back from yesterday).
	day := time.Now().UTC().AddDate(0, 0, -1)
	for day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
		day = day.AddDate(0, 0, -1)
	}
	dayStr := day.Format("2006-01-02")

	// The day already has its pairs. The first argument is the
	// working date, not a row id.
	require.NoError(t, db.RecordWFHCoPresencePair(ctx, dayStr, alice, bob))

	mark := copresenceInsertMarker(t, db)
	require.NoError(t, svc.BackfillCoPresence(ctx))

	assert.Equal(t, 0, mark(dayStr),
		"a day that already has its pairs must not be rewritten")
}

// TestBackfillCoPresence_CoversTheDocumentedWorkingDays pins the
// pass's window: the last seven working days. The days-back counter
// used to be decremented but never read, so the pass wrote ten days'
// worth of pairs on every tick.
func TestBackfillCoPresence_CoversTheDocumentedWorkingDays(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, pickerTestConfig())
	for _, name := range []string{"Alice", "Bob", "Carol"} {
		seedPickerMember(t, ctx, db, name, name+"@example.com")
	}

	require.NoError(t, svc.BackfillCoPresence(ctx))

	rows, err := db.QueryContext(ctx, `SELECT DISTINCT working_date FROM wfh_co_presence`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	days := 0
	for rows.Next() {
		days++
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, 7, days,
		"the backfill covers the last seven working days, not ten")
}
