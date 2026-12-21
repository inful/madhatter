package rota

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/require"
)

// dutyDays returns the dates that have at least one rota row.
func dutyDays(t *testing.T, db *database.DB, date string) []database.RotaAssignment {
	t.Helper()
	rows, err := db.GetAssignmentsByDate(t.Context(), date)
	require.NoError(t, err)
	return rows
}

// nextBusinessDay returns the next weekday from today.
func nextBusinessDay(t *testing.T) time.Time {
	t.Helper()
	day := time.Now().UTC()
	for day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
		day = day.AddDate(0, 0, 1)
	}
	return day
}

// TestHandleLeaveChange_RefillsTheDayTheReconcilerEmptied pins that a
// duty day keeps somebody on it.
//
// The reconciler deletes a cover whose original assignment is gone —
// the member was removed from the team and the original row went with
// it. That leaves the day with no rows at all, and the cover pass
// cannot refill it: the engine looks for the leaver's own assignment
// and finds none, so it gives up with "member not scheduled".
func TestHandleLeaveChange_RefillsTheDayTheReconcilerEmptied(t *testing.T) {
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

	start := nextBusinessDay(t)
	require.NoError(t, engine.GenerateSchedule(ctx, start, start.AddDate(0, 0, 6)))

	rows, err := db.GetAssignmentsByDateRange(ctx,
		start.Format("2006-01-02"), start.AddDate(0, 0, 6).Format("2006-01-02"))
	require.NoError(t, err)
	aliceDay := ""
	for _, row := range rows {
		if row.MemberID == aliceID && !row.IsCover {
			aliceDay = row.Date
			break
		}
	}
	require.NotEmpty(t, aliceDay, "Alice must be on duty on one of the generated days")

	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, aliceDay, aliceDay, database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, sm.HandleLeaveChange(ctx, leaveID))
	require.NotEmpty(t, coversOn(t, db, aliceDay), "the leave day must have a cover")

	// The member's own assignment goes away — the cover is orphaned
	// and the reconciler will delete it, leaving the day empty.
	for _, row := range dutyDays(t, db, aliceDay) {
		if !row.IsCover {
			require.NoError(t, db.DeleteRotaAssignment(ctx, row.ID))
		}
	}

	require.NoError(t, sm.HandleLeaveChange(ctx, leaveID))

	require.NotEmpty(t, dutyDays(t, db, aliceDay),
		"the duty day must keep somebody on it")
}

// TestHandleLeaveEdit_RefillsTheWholeSpan pins that the days the leave
// moved to are staffed.
//
// The reconciler works on the span of the old and the new window, so
// the refill has to work on the same span: refilling only the old
// window left the new day with nobody on it.
func TestHandleLeaveEdit_RefillsTheWholeSpan(t *testing.T) {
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

	start := nextBusinessDay(t)
	require.NoError(t, engine.GenerateSchedule(ctx, start, start.AddDate(0, 0, 6)))

	rows, err := db.GetAssignmentsByDateRange(ctx,
		start.Format("2006-01-02"), start.AddDate(0, 0, 6).Format("2006-01-02"))
	require.NoError(t, err)
	aliceDay := ""
	for _, row := range rows {
		if row.MemberID == aliceID && !row.IsCover {
			aliceDay = row.Date
			break
		}
	}
	require.NotEmpty(t, aliceDay, "Alice must be on duty on one of the generated days")

	// The day the leave moves to has no rota rows at all yet. It must
	// be a business day: nobody is on duty at the weekend.
	newDay := testutil.NextBusinessDay(start.AddDate(0, 0, 10)).Format("2006-01-02")

	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, aliceDay, aliceDay, database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, db.UpdateLeaveRecord(ctx, leaveID, aliceID, newDay, newDay, "pending", database.LeaveTypeLeave))

	require.NoError(t, sm.HandleLeaveEdit(ctx, leaveID, aliceDay, aliceDay))

	require.NotEmpty(t, dutyDays(t, db, newDay),
		"the day the leave moved to must have somebody on duty")
}
