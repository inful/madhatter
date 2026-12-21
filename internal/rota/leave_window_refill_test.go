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

// TestHandleLeaveChange_FarFutureLeaveWritesNothingOutsideTheWindow
// pins that a leave outside the rota's rolling window does not write
// rota rows and does not move the R1 rotation anchor.
//
// The rota fills a rolling window. Writing a row beyond it leaves a
// gap between the last filled day and the new row, and the anchor
// moves to that row: every day generated after that is then derived
// by walking backwards from the far-future anchor, so the member
// order stops being a continuation of the days already on the board.
//
// A leave outside the window is applied when the window reaches it —
// the end state is the same, only the moment differs.
func TestHandleLeaveChange_FarFutureLeaveWritesNothingOutsideTheWindow(t *testing.T) {
	db, cleanup := setupFileTestDB(t)
	defer cleanup()

	ctx := context.Background()
	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)

	engine := NewEngine(db)
	sm := NewScheduleMaintenance(db)

	start := nextBusinessDay(t)
	require.NoError(t, engine.GenerateSchedule(ctx, start, start.AddDate(0, 0, 6)))

	anchorBefore, _, _, err := db.GetR1RotationState(ctx)
	require.NoError(t, err)
	require.False(t, anchorBefore.IsZero(), "the schedule must have seeded the anchor")

	// A leave six months out — well beyond the rota's window.
	farStart := start.AddDate(0, 6, 0)
	farEnd := farStart.AddDate(0, 0, 2)
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID(t, db),
		farStart.Format("2006-01-02"), farEnd.Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)

	require.NoError(t, sm.HandleLeaveChange(ctx, leaveID))

	for d := farStart; !d.After(farEnd); d = d.AddDate(0, 0, 1) {
		rows, rowsErr := db.GetAssignmentsByDate(ctx, d.Format("2006-01-02"))
		require.NoError(t, rowsErr)
		require.Empty(t, rows, "a leave outside the window must not write rota rows for %s", d.Format("2006-01-02"))
	}

	anchorAfter, _, _, err := db.GetR1RotationState(ctx)
	require.NoError(t, err)
	require.Equal(t, anchorBefore.UTC().Truncate(24*time.Hour), anchorAfter.UTC().Truncate(24*time.Hour),
		"a leave outside the window must not move the rotation anchor")
}

// aliceID returns the id of the member seeded as Alice.
func aliceID(t *testing.T, db *database.DB) string {
	t.Helper()
	members, err := db.GetActiveTeamMembers(t.Context())
	require.NoError(t, err)
	for _, m := range members {
		if m.Name == "Alice" {
			return m.ID
		}
	}
	t.Fatal("Alice is not in the team")
	return ""
}

// TestHandleLeaveChange_FarFutureLeaveIsCoveredWhenTheWindowReachesIt
// pins that deferring the fill does not lose the leave: when the rota
// reaches the leave's dates, the days are staffed, exactly as if the
// leave had been approved on the day it starts.
//
// The rota's model: the duty member for a day is the rotation slot,
// and a member who is away on their own slot gets a cover. So the
// days are staffed whether or not this particular leave collides with
// the leaver's rotation slot.
func TestHandleLeaveChange_FarFutureLeaveIsCoveredWhenTheWindowReachesIt(t *testing.T) {
	db, cleanup := setupFileTestDB(t)
	defer cleanup()

	ctx := context.Background()
	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)

	engine := NewEngine(db)
	sm := NewScheduleMaintenance(db)

	start := nextBusinessDay(t)
	require.NoError(t, engine.GenerateSchedule(ctx, start, start.AddDate(0, 0, 6)))

	farStart := start.AddDate(0, 6, 0)
	farEnd := farStart.AddDate(0, 0, 2)
	alice := aliceID(t, db)
	leaveID, err := db.CreateLeaveRecord(ctx, alice,
		farStart.Format("2006-01-02"), farEnd.Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)

	require.NoError(t, sm.HandleLeaveChange(ctx, leaveID))

	// The rota reaches the leave's dates: the ordinary fill runs for
	// that window, and the cover pass assigns the cover.
	require.NoError(t, engine.GenerateSchedule(ctx, farStart, farEnd))
	require.NoError(t, sm.engine.AssignCoversForActiveLeaves(ctx))

	for d := farStart; !d.After(farEnd); d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		rows, err := db.GetAssignmentsByDate(ctx, d.Format("2006-01-02"))
		require.NoError(t, err)
		require.NotEmpty(t, rows, "the day %s must be staffed", d.Format("2006-01-02"))
	}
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
