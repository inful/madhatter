package rota

import (
	"context"
	"testing"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/require"
)

// TestReconcileCovers_LeavesTheSwappedCoversAlone pins that the
// reconciler does not undo an accepted HAT swap.
//
// The engine's cover writer leaves is_swapped=1 rows strictly alone:
// the swap owns them, not the cover scheduler. The reconciler had no
// such check, so deleting or shortening the leave behind a swapped
// cover silently undid the swap while the hat_swaps row still said
// "accepted".
func TestReconcileCovers_LeavesTheSwappedCoversAlone(t *testing.T) {
	db, cleanup := setupFileTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	carolID, err := db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)
	require.NotEmpty(t, carolID)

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

	// The leave, and the cover that comes with it.
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, aliceDay, aliceDay, database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, sm.HandleLeaveChange(ctx, leaveID))

	cover := coverRowOn(t, db, aliceDay)
	require.NotNil(t, cover, "the leave day must have a cover")
	require.False(t, cover.IsSwapped)

	// The cover takes part in an accepted swap: the two rows trade
	// their members and are marked is_swapped=1. The other row is on
	// another day — a swap trades one day for another.
	target := otherRowOn(t, rows, cover)
	require.NotNil(t, target, "the swap needs a second row")
	swapID, err := db.CreateHatSwap(ctx, cover.ID, target.ID, cover.MemberID, target.MemberID)
	require.NoError(t, err)
	require.NoError(t, db.ExecuteSwap(ctx, swapID))

	// The leave behind the cover moves away, so the cover is stale.
	newDay := start.AddDate(0, 0, 10).Format("2006-01-02")
	require.NoError(t, db.UpdateLeaveRecord(ctx, leaveID, aliceID, newDay, newDay, "pending", database.LeaveTypeLeave))
	require.NoError(t, sm.HandleLeaveEdit(ctx, leaveID, aliceDay, aliceDay))

	surviving := rowByID(t, db, aliceDay, cover.ID)
	require.NotNil(t, surviving, "the reconciler must not delete a cover the swap owns")
	require.True(t, surviving.IsSwapped, "the swapped cover keeps its swap flag")
}

// coverRowOn returns the cover row on the given date, or nil.
func coverRowOn(t *testing.T, db *database.DB, date string) *database.RotaAssignment {
	t.Helper()
	rows, err := db.GetAssignmentsByDate(t.Context(), date)
	require.NoError(t, err)
	for i := range rows {
		if rows[i].IsCover {
			return &rows[i]
		}
	}
	return nil
}

// otherRowOn returns the first row in the list that is neither the
// given row nor a row on the same day, or nil. A swap trades one day
// for another, so the two sides must be on different days.
func otherRowOn(t *testing.T, rows []database.RotaAssignment, cover *database.RotaAssignment) *database.RotaAssignment {
	t.Helper()
	for i := range rows {
		if rows[i].ID != cover.ID && !rows[i].IsCover && rows[i].Date != cover.Date {
			return &rows[i]
		}
	}
	return nil
}

// rowByID returns the row with the given id on the date, or nil.
func rowByID(t *testing.T, db *database.DB, date, id string) *database.RotaAssignment {
	t.Helper()
	rows, err := db.GetAssignmentsByDate(t.Context(), date)
	require.NoError(t, err)
	for i := range rows {
		if rows[i].ID == id {
			return &rows[i]
		}
	}
	return nil
}
