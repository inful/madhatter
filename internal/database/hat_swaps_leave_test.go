package database

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestValidateSwapAssignments_RefusesADayTheRequesterIsAway pins
// that a swap cannot hand someone a duty day they are on leave for.
//
// The swap moves the target's day onto the requester. If the requester
// is away that day, the day ends up with nobody on it: the leave's
// covers were assigned for the days the requester held when the leave
// was approved, and the swap hands them a day they do not hold.
//
// The WFH swap refuses the same thing; the HAT swap did not.
func TestValidateSwapAssignments_RefusesADayTheRequesterIsAway(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	today := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
	later := time.Now().UTC().AddDate(0, 0, 14).Format("2006-01-02")

	aliceDay, err := db.CreateRotaAssignment(ctx, today, aliceID, false, nil)
	require.NoError(t, err)
	bobDay, err := db.CreateRotaAssignment(ctx, later, bobID, false, nil)
	require.NoError(t, err)

	// Alice is away on the day Bob holds.
	_, err = db.CreateLeaveRecord(ctx, aliceID, later, later, LeaveTypeLeave)
	require.NoError(t, err)

	_, _, err = db.ValidateSwapAssignments(ctx, aliceDay, bobDay, aliceID)
	require.ErrorIs(t, err, ErrSwapRequesterAway,
		"a swap must not hand someone a duty day they are away for")
}

// TestExecuteSwap_RefusesADayTheRequesterIsAway pins the same rule
// at the acceptance: a leave approved after the swap was asked for
// still blocks it.
func TestExecuteSwap_RefusesADayTheRequesterIsAway(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	today := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
	later := time.Now().UTC().AddDate(0, 0, 14).Format("2006-01-02")

	aliceDay, err := db.CreateRotaAssignment(ctx, today, aliceID, false, nil)
	require.NoError(t, err)
	bobDay, err := db.CreateRotaAssignment(ctx, later, bobID, false, nil)
	require.NoError(t, err)

	// The swap is asked for before Alice's leave is approved.
	swapID, err := db.CreateHatSwap(ctx, aliceDay, bobDay, aliceID, bobID)
	require.NoError(t, err)

	_, err = db.CreateLeaveRecord(ctx, aliceID, later, later, LeaveTypeLeave)
	require.NoError(t, err)

	err = db.ExecuteSwap(ctx, swapID)
	require.ErrorIs(t, err, ErrSwapRequesterAway,
		"a leave approved after the swap was asked for must still block it")

	// The day is still Bob's.
	assignment, err := db.GetAssignmentByID(ctx, bobDay)
	require.NoError(t, err)
	assert.Equal(t, bobID, assignment.MemberID,
		"the refused swap must not have moved the day")
}

// TestValidateSwapAssignments_RefusesADayTheTargetIsAway pins the
// mirror of the requester rule: the target takes the requester's day,
// so a target who is away that day must not be handed it either.
//
// The web's target picker lists every future assignment of another
// member, so a target who is on leave that day was offered — and the
// swap would have left that day with nobody on it.
func TestValidateSwapAssignments_RefusesADayTheTargetIsAway(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	today := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
	later := time.Now().UTC().AddDate(0, 0, 14).Format("2006-01-02")

	aliceDay, err := db.CreateRotaAssignment(ctx, today, aliceID, false, nil)
	require.NoError(t, err)
	bobDay, err := db.CreateRotaAssignment(ctx, later, bobID, false, nil)
	require.NoError(t, err)

	// Bob is away on the day Alice holds — the day he would take.
	_, err = db.CreateLeaveRecord(ctx, bobID, today, today, LeaveTypeLeave)
	require.NoError(t, err)

	_, _, err = db.ValidateSwapAssignments(ctx, aliceDay, bobDay, aliceID)
	require.ErrorIs(t, err, ErrSwapTargetAway,
		"a swap must not hand the target a duty day they are away for")
}
