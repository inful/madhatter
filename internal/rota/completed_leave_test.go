package rota

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/require"
)

// TestReassignCovers_KeepsTheCoverOfAFinishedAbsence pins the
// history the rota keeps.
//
// The leave history is kept for a quarter, and a leave that has ended
// is marked completed. The reconciler that judges a cover stale asks
// "was the original member away on that day?" and answers from the
// leave index — which filtered the completed rows out. So the cover
// of an absence that is over was judged stale and deleted, on every
// server start, and nothing refilled the day: the rota said Alice
// was on duty on a day somebody else covered for her.
//
// The cover of a finished absence is the record of who covered for
// whom. It stays.
func TestReassignCovers_KeepsTheCoverOfAFinishedAbsence(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Charlie", "charlie@example.com", nil)
	require.NoError(t, err)

	engine := NewEngine(db)
	maintenance := NewScheduleMaintenance(db)

	startDate := time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC)
	endDate := time.Date(2024, 1, 19, 0, 0, 0, 0, time.UTC)
	require.NoError(t, engine.GenerateSchedule(ctx, startDate, endDate))

	aliceDay := assignedDay(t, ctx, db, aliceID, "2024-01-15", "2024-01-19")

	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, aliceDay, aliceDay, database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, maintenance.HandleLeaveChange(ctx, leaveID))

	covers := snapshotCovers(t, ctx, db, aliceDay, aliceDay)
	require.NotEmpty(t, covers[aliceDay], "precondition: the day must have a cover")

	// The absence is over: the leave is marked completed.
	require.NoError(t, db.UpdateLeaveStatus(ctx, leaveID, database.LeaveStatusCompleted))

	_, err = maintenance.ReassignCovers(ctx)
	require.NoError(t, err)

	covers = snapshotCovers(t, ctx, db, aliceDay, aliceDay)
	require.NotEmpty(t, covers[aliceDay],
		"a finished absence must keep its cover — the row records who covered for whom")
}
