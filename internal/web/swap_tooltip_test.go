package web

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGetUpcomingPresenceFrom_ShowsSwapBadgeOnBothDays pins the
// batched swap tooltip: the swap behind an assignment is looked up
// for the whole window at once, and both days the swap touches carry
// the tooltip -- the requester's day and the target's.
func TestGetUpcomingPresenceFrom_ShowsSwapBadgeOnBothDays(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// UTC: the presence list's days are the UTC days.
	start := testutil.NextBusinessDay(time.Now().UTC().AddDate(0, 0, 7))
	next := testutil.NextBusinessDay(start.AddDate(0, 0, 1))

	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, start.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, next.Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)

	swapID, err := db.CreateHatSwap(ctx, aliceAssignmentID, bobAssignmentID, aliceID, bobID)
	require.NoError(t, err)
	require.NoError(t, db.ExecuteSwap(ctx, swapID))

	handler := &Handler{db: db}
	members, err := handler.db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	presence, err := handler.getUpcomingPresenceFrom(ctx, start, members)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(presence), 2)

	// Both days of the swap carry the tooltip: the swap touches the
	// requester's assignment and the target's, and one query answers
	// for both.
	for _, day := range presence[:2] {
		assert.True(t, day.AssignedSwapped, "day %s is a swapped day", day.DateISO)
		assert.Contains(t, day.AssignedSwapInfo, "Accepted swap:", "day %s carries the swap tooltip", day.DateISO)
		assert.Contains(t, day.AssignedSwapInfo, "Alice")
		assert.Contains(t, day.AssignedSwapInfo, "Bob")
	}
}
