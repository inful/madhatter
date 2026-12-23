package database

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestPruneOldAssignments_TakesTheSwapsWithIt pins that the swap
// history is bounded.
//
// The swaps table has no reaper of its own: the rows are a history of
// who traded which HAT day, and the only thing that removed them was
// the admin's per-row delete. It is bounded all the same, because
// every swap row points at two rota assignments and those are pruned
// as the rota's window rolls forward — the foreign keys cascade.
//
// The cascade is the reason the table does not grow without end, so
// it is worth pinning: a change to the prune, or to the foreign keys,
// would let the history grow for ever.
func TestPruneOldAssignments_TakesTheSwapsWithIt(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// An assignment from long ago, and one from yesterday.
	old := time.Now().UTC().AddDate(0, 0, -200).Format("2006-01-02")
	recent := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")

	oldID, err := db.CreateRotaAssignment(ctx, old, aliceID, false, nil)
	require.NoError(t, err)
	recentID, err := db.CreateRotaAssignment(ctx, recent, bobID, false, nil)
	require.NoError(t, err)

	// A swap between the two days.
	swapID, err := db.CreateHatSwap(ctx, oldID, recentID, aliceID, bobID)
	require.NoError(t, err)

	require.NoError(t, db.PruneOldAssignments(ctx))

	// The pruned assignment took the swap with it: the row that
	// pointed at it is gone.
	_, err = db.GetHatSwapByID(ctx, swapID)
	require.ErrorIs(t, err, sql.ErrNoRows,
		"the swap must go with the assignment it pointed at")
}
