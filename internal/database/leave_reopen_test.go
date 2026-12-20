package database

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUpdateLeaveRecord_ReopensACompletedLeave pins that editing a
// completed leave into the future makes it an absence again.
//
// The edit path preserves the row's status, because the scheduling
// engine owns it. But a completed leave that the edit moves into the
// future is no longer over: keeping it completed would leave the
// member un-backed on days the rota still names them for, with no
// cover ever assigned.
func TestUpdateLeaveRecord_ReopensACompletedLeave(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	ended := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
	leaveID, err := db.CreateLeaveRecord(ctx, memberID, ended, ended, LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, db.CompleteEndedLeaveRecords(ctx))

	rec, err := db.GetLeaveByID(ctx, leaveID)
	require.NoError(t, err)
	require.Equal(t, LeaveStatusCompleted, rec.Status, "the fixture must start completed")

	// The edit moves the leave into the future.
	future := time.Now().UTC().AddDate(0, 0, 10).Format("2006-01-02")
	require.NoError(t, db.UpdateLeaveRecord(ctx, leaveID, memberID, future, future, rec.Status, LeaveTypeLeave))

	rec, err = db.GetLeaveByID(ctx, leaveID)
	require.NoError(t, err)
	assert.NotEqual(t, LeaveStatusCompleted, rec.Status,
		"a leave that runs into the future must be an absence again")
	assert.Equal(t, future, rec.StartDate.Format("2006-01-02"))
}

// TestUpdateLeaveRecord_KeepsACompletedLeaveInThePast pins the other
// half: an edit that leaves the leave in the past keeps it completed.
func TestUpdateLeaveRecord_KeepsACompletedLeaveInThePast(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	ended := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")
	leaveID, err := db.CreateLeaveRecord(ctx, memberID, ended, ended, LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, db.CompleteEndedLeaveRecords(ctx))

	// The edit moves the leave further into the past.
	older := time.Now().UTC().AddDate(0, 0, -20).Format("2006-01-02")
	require.NoError(t, db.UpdateLeaveRecord(ctx, leaveID, memberID, older, older, LeaveStatusCompleted, LeaveTypeLeave))

	rec, err := db.GetLeaveByID(ctx, leaveID)
	require.NoError(t, err)
	assert.Equal(t, LeaveStatusCompleted, rec.Status,
		"a leave that stays in the past must stay completed")
}
