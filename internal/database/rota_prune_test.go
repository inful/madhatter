package database

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestPruneOldAssignments pins the rota table's bound: the rota grows
// by two rows per business day — the original and its cover — and
// nothing removed them, so a long-lived installation grew without
// bound.
//
// The prune keeps the same horizon the leave records use, and it
// removes a cover and the original it covers together: they share a
// date, and the self-reference (ON DELETE SET NULL) must not fire on
// a row that survives.
func TestPruneOldAssignments(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// An assignment from long ago, and one from yesterday.
	old := time.Now().UTC().AddDate(0, 0, -200).Format("2006-01-02")
	recent := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")

	_, err = db.CreateRotaAssignment(ctx, old, aliceID, false, nil)
	require.NoError(t, err)
	_, err = db.CreateRotaAssignment(ctx, recent, aliceID, false, nil)
	require.NoError(t, err)

	require.NoError(t, db.PruneOldAssignments(ctx))

	all, err := db.GetAssignmentsByDateRange(ctx, "1970-01-01", "2100-01-01")
	require.NoError(t, err)
	require.Len(t, all, 1, "only the recent assignment survives")
	require.Equal(t, recent, all[0].Date)
}

// TestPruneAssignmentsBefore_KeepsCoversWithTheirOriginal pins that a
// cover and the original it covers go together. The cover's
// original_assignment_id self-references the original row
// (ON DELETE SET NULL): deleting the original alone would leave the
// cover with a NULL link, and the reconciler would then judge the
// cover stale and delete it.
func TestPruneAssignmentsBefore_KeepsCoversWithTheirOriginal(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	old := time.Now().UTC().AddDate(0, 0, -200).Format("2006-01-02")

	originalID, err := db.CreateRotaAssignment(ctx, old, aliceID, false, nil)
	require.NoError(t, err)
	_, err = db.CreateRotaAssignment(ctx, old, bobID, true, &originalID)
	require.NoError(t, err)

	require.NoError(t, db.PruneAssignmentsBefore(ctx, time.Now().UTC().Format("2006-01-02")))

	all, err := db.GetAssignmentsByDateRange(ctx, "1970-01-01", "2100-01-01")
	require.NoError(t, err)
	require.Empty(t, all, "the original and its cover are removed together")
}
