package database

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestValidateSwapAssignments_SameDate_ReturnsErrSwapSameDate pins the
// guard against a swap that names two rows on the same date.
//
// The swap form offers every other member's future rows, unfiltered
// by date, so a member could name their own cover row for a day and
// somebody else's row for the same day. The dashboard's HAT cell then
// showed somebody who was away, and the calendar feed gave them a
// support event on a day they are not in.
func TestValidateSwapAssignments_SameDate_ReturnsErrSwapSameDate(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	date := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, date, aliceID, false, nil)
	require.NoError(t, err)
	// A cover row on the same day: the second row of that date.
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, date, bobID, true, nil)
	require.NoError(t, err)

	_, _, err = db.ValidateSwapAssignments(ctx, aliceAssignmentID, bobAssignmentID, aliceID)
	require.ErrorIs(t, err, ErrSwapSameDate)
}

// TestCreateHatSwap_SameDateRejected pins the same guard at the
// insert: a swap row that names two rows on the same date must not
// reach the table, whatever the caller did.
func TestCreateHatSwap_SameDateRejected(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	date := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, date, aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, date, bobID, true, nil)
	require.NoError(t, err)

	_, err = db.CreateHatSwap(ctx, aliceAssignmentID, bobAssignmentID, aliceID, bobID)
	require.ErrorIs(t, err, ErrSwapSameDate)

	// Nothing was written.
	swaps, err := db.GetSwapsForMember(ctx, aliceID)
	require.NoError(t, err)
	assert.Empty(t, swaps)
}
