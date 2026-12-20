package wfh

import (
	"context"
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
