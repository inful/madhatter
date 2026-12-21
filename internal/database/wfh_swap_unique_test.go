package database

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCreateWFHAssignmentSwap_RefusesASecondPendingSwap pins the
// unique index on the pending swaps.
//
// The check before the insert and the insert itself are not one step,
// so two requests that arrive together can both pass the check. The
// index is the real guard: the second insert is refused, and the
// caller is told so with a sentinel it can answer with a conflict
// instead of a server fault.
func TestCreateWFHAssignmentSwap_RefusesASecondPendingSwap(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	requesterID, err := db.AddTeamMember(ctx, "alice@example.com", "alice@example.com", nil)
	require.NoError(t, err)
	targetID, err := db.AddTeamMember(ctx, "bob@example.com", "bob@example.com", nil)
	require.NoError(t, err)

	future := time.Now().UTC().AddDate(0, 0, 5).Format("2006-01-02")
	assignedID := seedAssignedWFH(t, ctx, db, requesterID, future)

	_, err = db.CreateWFHAssignmentSwap(ctx, assignedID, targetID, future)
	require.NoError(t, err)

	// The second swap for the same request is refused.
	_, err = db.CreateWFHAssignmentSwap(ctx, assignedID, targetID, future)
	require.ErrorIs(t, err, ErrWFHSwapExists)

	// A cancelled swap releases the row: the index only covers the
	// pending ones.
	pending, err := db.GetPendingWFHSwapForRequesterRow(ctx, assignedID)
	require.NoError(t, err)
	require.NotNil(t, pending)
	require.NoError(t, db.UpdateWFHAssignmentSwapStatus(ctx, pending.ID, "cancelled", time.Now().UTC()))

	_, err = db.CreateWFHAssignmentSwap(ctx, assignedID, targetID, future)
	require.NoError(t, err, "a cancelled swap releases the row")
}

// TestGetAcceptedSwapsForAssignments_OnlyTheGivenRows pins the
// batched swap lookup the dashboard uses: it answers for the
// assignments it is given, and for nothing else.
func TestGetAcceptedSwapsForAssignments_OnlyTheGivenRows(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	day := time.Now().UTC().AddDate(0, 0, 3).Format("2006-01-02")
	nextDay := time.Now().UTC().AddDate(0, 0, 4).Format("2006-01-02")
	aliceAssignment, err := db.CreateRotaAssignment(ctx, day, aliceID, false, nil)
	require.NoError(t, err)
	bobAssignment, err := db.CreateRotaAssignment(ctx, nextDay, bobID, false, nil)
	require.NoError(t, err)

	swapID, err := db.CreateHatSwap(ctx, aliceAssignment, bobAssignment, aliceID, bobID)
	require.NoError(t, err)
	require.NoError(t, db.ExecuteSwap(ctx, swapID))

	swaps, err := db.GetAcceptedSwapsForAssignments(ctx, []string{aliceAssignment, bobAssignment})
	require.NoError(t, err)
	require.Len(t, swaps, 1, "the swap behind the given assignments")
	assert.Equal(t, aliceAssignment, swaps[0].RequesterAssignmentID)
	assert.Equal(t, bobAssignment, swaps[0].TargetAssignmentID)

	// An assignment the swap does not touch gets nothing.
	swaps, err = db.GetAcceptedSwapsForAssignments(ctx, []string{"some-other-assignment"})
	require.NoError(t, err)
	assert.Empty(t, swaps)

	// No assignments at all is no query, not a failure.
	swaps, err = db.GetAcceptedSwapsForAssignments(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, swaps)
}
