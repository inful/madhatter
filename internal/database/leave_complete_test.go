package database

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCompleteEndedLeaveRecords pins that a finished absence stops
// being an absence, without the row going away.
//
// A leave that ended yesterday used to be deleted the next morning.
// The row now survives — it is the record of who was away, and when
// — but its status must say the absence is over: the engine assigns
// covers for active leave, and the queries that ask "who is away"
// must not report a finished one.
func TestCompleteEndedLeaveRecords(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	now := time.Now().UTC()

	// An absence that ended yesterday.
	endedID, err := db.CreateLeaveRecord(ctx, memberID,
		now.AddDate(0, 0, -5).Format("2006-01-02"),
		now.AddDate(0, 0, -1).Format("2006-01-02"), LeaveTypeLeave)
	require.NoError(t, err)

	// An absence that is still running.
	futureID, err := db.CreateLeaveRecord(ctx, memberID,
		now.AddDate(0, 0, 1).Format("2006-01-02"),
		now.AddDate(0, 0, 3).Format("2006-01-02"), LeaveTypeLeave)
	require.NoError(t, err)

	require.NoError(t, db.CompleteEndedLeaveRecords(ctx))

	// The finished absence is completed and still there.
	ended, err := db.GetLeaveByID(ctx, endedID)
	require.NoError(t, err, "the finished leave must survive")
	assert.Equal(t, LeaveStatusCompleted, ended.Status)

	// The running one is untouched.
	future, err := db.GetLeaveByID(ctx, futureID)
	require.NoError(t, err)
	assert.NotEqual(t, LeaveStatusCompleted, future.Status,
		"a leave that has not ended must not be marked completed")
}
