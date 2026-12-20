package rota

import (
	"context"
	"testing"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCoverPass_RepointsASwappedCoverWhoseMemberCannotServe pins that
// a cover a swap put on somebody is re-pointed when that somebody can
// no longer serve.
//
// The engine's cover writer left every is_swapped=1 row strictly
// alone: the swap owns it. But the rule never asked whether the
// member the swap put there can still serve. Carol's swapped-in cover
// for a day stayed Carol's even after Carol booked leave for that
// day, and the rota named somebody who was away as the cover.
func TestCoverPass_RepointsASwappedCoverWhoseMemberCannotServe(t *testing.T) {
	db, cleanup := setupFileTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	carolID, err := db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Dave", "dave@example.com", nil)
	require.NoError(t, err)

	engine := NewEngine(db)
	sm := NewScheduleMaintenance(db)

	start := nextBusinessDay(t)
	end := start.AddDate(0, 0, 6)
	require.NoError(t, engine.GenerateSchedule(ctx, start, end))

	rows, err := db.GetAssignmentsByDateRange(ctx, start.Format("2006-01-02"), end.Format("2006-01-02"))
	require.NoError(t, err)

	aliceDay := ""
	for i := range rows {
		if rows[i].MemberID == aliceID && !rows[i].IsCover {
			aliceDay = rows[i].Date
			break
		}
	}
	require.NotEmpty(t, aliceDay, "Alice must be on duty on one of the generated days")

	var carolRow *database.RotaAssignment
	for i := range rows {
		if rows[i].MemberID == carolID && !rows[i].IsCover && rows[i].Date != aliceDay {
			carolRow = &rows[i]
			break
		}
	}
	require.NotNil(t, carolRow, "Carol must be on duty on another generated day")

	// Alice is away that day, so somebody covers.
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, aliceDay, aliceDay, database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, sm.HandleLeaveChange(ctx, leaveID))

	cover := coverRowOn(t, db, aliceDay)
	require.NotNil(t, cover, "the leave day must have a cover")

	// Put Bob on the cover so the swap has a known requester.
	_, err = db.ExecContext(ctx,
		`UPDATE rota_assignments SET member_id = ? WHERE id = ?`, bobID, cover.ID)
	require.NoError(t, err)

	// The cover takes part in an accepted swap with Carol's own day:
	// Carol ends up on the cover.
	swapID, err := db.CreateHatSwap(ctx, cover.ID, carolRow.ID, bobID, carolID)
	require.NoError(t, err)
	require.NoError(t, db.ExecuteSwap(ctx, swapID))

	swapped := rowByID(t, db, aliceDay, cover.ID)
	require.NotNil(t, swapped)
	require.Equal(t, carolID, swapped.MemberID, "the swap puts Carol on the cover")

	// Carol books leave for that day: she cannot serve it any more.
	carolLeaveID, err := db.CreateLeaveRecord(ctx, carolID, aliceDay, aliceDay, database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, sm.HandleLeaveChange(ctx, carolLeaveID))

	after := rowByID(t, db, aliceDay, cover.ID)
	require.NotNil(t, after)
	assert.NotEqual(t, carolID, after.MemberID,
		"a cover the swap put on somebody who cannot serve must be re-pointed")
	assert.NotEqual(t, aliceID, after.MemberID, "the member on leave cannot cover their own day")
}
