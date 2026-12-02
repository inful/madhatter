package rota

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/require"
)

// assignedDay returns the first date in [from, to] on which the
// member holds the original (non-cover) assignment.
func assignedDay(t *testing.T, ctx context.Context, db *database.DB, memberID, from, to string) string {
	t.Helper()

	assignments, err := db.GetAssignmentsByDateRange(ctx, from, to)
	require.NoError(t, err)
	for i := range assignments {
		if assignments[i].MemberID == memberID && !assignments[i].IsCover {
			return assignments[i].Date
		}
	}
	t.Fatalf("member %s has no assignment between %s and %s", memberID, from, to)
	return ""
}

// moveCoverTo points the cover on the given day at the given member,
// the way an out-of-band edit (or the ad-hoc path choosing someone
// else) would leave it on disk.
func moveCoverTo(t *testing.T, ctx context.Context, db *database.DB, date, memberID string) {
	t.Helper()

	assignments, err := db.GetAssignmentsByDate(ctx, date)
	require.NoError(t, err)
	coverID := ""
	for i := range assignments {
		if assignments[i].IsCover {
			coverID = assignments[i].ID
		}
	}
	require.NotEmpty(t, coverID, "no cover row on %s to move", date)

	res, err := db.ExecContext(ctx, `UPDATE rota_assignments SET member_id = ? WHERE id = ?`, memberID, coverID)
	require.NoError(t, err)
	affected, err := res.RowsAffected()
	require.NoError(t, err)
	require.Equal(t, int64(1), affected, "the cover row must actually be moved")
}

// TestReassignCovers_KeepsExistingCover pins the property the
// startup hook depends on: the hook must not re-point a cover that
// the ad-hoc path chose.
//
// The ad-hoc path and the reassign path compute the cover from
// different rotation anchors, so they can land on different people.
// A hook that re-points would swap the HAT for that day on every
// deploy — the symptom this fix exists for.
func TestReassignCovers_KeepsExistingCover(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Charlie", "charlie@example.com", nil)
	require.NoError(t, err)
	daveID, err := db.AddTeamMember(ctx, "Dave", "dave@example.com", nil)
	require.NoError(t, err)

	engine := NewEngine(db)
	maintenance := NewScheduleMaintenance(db)

	startDate := time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC)
	endDate := time.Date(2024, 1, 19, 0, 0, 0, 0, time.UTC)
	require.NoError(t, engine.GenerateSchedule(ctx, startDate, endDate))

	bobDay := assignedDay(t, ctx, db, bobID, "2024-01-15", "2024-01-19")

	leaveID, err := db.CreateLeaveRecord(ctx, bobID, bobDay, bobDay, database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, maintenance.HandleLeaveChange(ctx, leaveID))

	// Move the cover to Dave by hand: the two paths disagreeing on
	// who covers a day looks exactly like this on disk.
	moveCoverTo(t, ctx, db, bobDay, daveID)

	result, err := maintenance.ReassignCovers(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, result.LeavesProcessed)
	require.Equal(t, 0, result.CoversChanged, "the hook must not re-point a cover that can still serve")

	covers := snapshotCovers(t, ctx, db, bobDay, bobDay)
	require.Equal(t, daveID, covers[bobDay], "the existing cover must survive the hook")
}

// TestReassignCovers_RepointsCoverThatCannotServe is the other side
// of the rule: a cover naming someone who is on leave that day
// cannot serve, and the hook must move it to someone who can.
func TestReassignCovers_RepointsCoverThatCannotServe(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Charlie", "charlie@example.com", nil)
	require.NoError(t, err)
	daveID, err := db.AddTeamMember(ctx, "Dave", "dave@example.com", nil)
	require.NoError(t, err)

	engine := NewEngine(db)
	maintenance := NewScheduleMaintenance(db)

	startDate := time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC)
	endDate := time.Date(2024, 1, 19, 0, 0, 0, 0, time.UTC)
	require.NoError(t, engine.GenerateSchedule(ctx, startDate, endDate))

	bobDay := assignedDay(t, ctx, db, bobID, "2024-01-15", "2024-01-19")

	leaveID, err := db.CreateLeaveRecord(ctx, bobID, bobDay, bobDay, database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, maintenance.HandleLeaveChange(ctx, leaveID))

	// Dave covers the day, but Dave is on leave that day too: the
	// cover names someone who cannot serve.
	moveCoverTo(t, ctx, db, bobDay, daveID)
	daveLeaveID, err := db.CreateLeaveRecord(ctx, daveID, bobDay, bobDay, database.LeaveTypeLeave)
	require.NoError(t, err)
	_ = daveLeaveID

	result, err := maintenance.ReassignCovers(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, result.LeavesProcessed)
	require.Equal(t, 1, result.CoversChanged, "a cover naming someone on leave must be moved")

	covers := snapshotCovers(t, ctx, db, bobDay, bobDay)
	require.NotEmpty(t, covers[bobDay], "the day must still have a cover")
	require.NotEqual(t, daveID, covers[bobDay], "the cover must no longer name the member on leave")
}
