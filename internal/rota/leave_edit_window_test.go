package rota

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHandleLeaveEdit_ReconcilesTheOldWindow pins the covers of a
// leave whose dates moved. The member is no longer away on the days
// the leave used to cover, so the cover on those days is stale and
// must go — otherwise the rota shows somebody covering a colleague
// who is at their desk.
func TestHandleLeaveEdit_ReconcilesTheOldWindow(t *testing.T) {
	db, cleanup := setupFileTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)

	engine := NewEngine(db)
	sm := NewScheduleMaintenance(db)

	start := testutil.NextBusinessDay(time.Now().UTC())
	require.NoError(t, engine.GenerateSchedule(ctx, start, start.AddDate(0, 0, 6)))

	rows, err := db.GetAssignmentsByDateRange(ctx,
		start.Format("2006-01-02"), start.AddDate(0, 0, 6).Format("2006-01-02"))
	require.NoError(t, err)
	aliceDays := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.MemberID == aliceID && !row.IsCover {
			aliceDays = append(aliceDays, row.Date)
		}
	}
	require.GreaterOrEqual(t, len(aliceDays), 2, "Alice must be on duty on at least two days")

	oldStart, oldEnd := aliceDays[0], aliceDays[0]
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, oldStart, oldEnd, database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, engine.AssignCoversForActiveLeaves(ctx))

	require.NotEmpty(t, coversOn(t, db, oldStart), "the leave day must have a cover before the edit")

	// Move the leave to a later day.
	newStart := aliceDays[1]
	require.NoError(t, db.UpdateLeaveRecord(ctx, leaveID, aliceID, newStart, newStart, "pending", database.LeaveTypeLeave))

	require.NoError(t, sm.HandleLeaveEdit(ctx, leaveID, oldStart, oldEnd))

	assert.Empty(t, coversOn(t, db, oldStart),
		"the cover on the old day must be removed — Alice is not away that day any more")
	assert.NotEmpty(t, coversOn(t, db, newStart),
		"the new day must have a cover")
}

// coversOn returns the members covering the given date.
func coversOn(t *testing.T, db *database.DB, date string) []string {
	t.Helper()
	rows, err := db.GetAssignmentsByDate(t.Context(), date)
	require.NoError(t, err)
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.IsCover {
			out = append(out, row.MemberID)
		}
	}
	return out
}
