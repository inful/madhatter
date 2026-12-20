package rota

import (
	"context"
	"testing"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRegenerateSchedule_KeepsTheSwappedDays pins that a schedule
// regeneration leaves the days an accepted swap owns alone.
//
// RegenerateSchedule deleted every assignment in the range, and
// hat_swaps points at the assignments with ON DELETE CASCADE: the
// swap rows went with them, processDate recreated each day with its
// pre-swap owner, and the swap vanished from the history, the
// dashboard and `swap reconcile --all`.
func TestRegenerateSchedule_KeepsTheSwappedDays(t *testing.T) {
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
	end := start.AddDate(0, 0, 6)
	require.NoError(t, engine.GenerateSchedule(ctx, start, end))

	rows, err := db.GetAssignmentsByDateRange(ctx, start.Format("2006-01-02"), end.Format("2006-01-02"))
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(rows), 2)

	first, second := rows[0], rows[1]
	require.NotEqual(t, first.MemberID, second.MemberID, "the swap needs two different members")

	swapID, err := db.CreateHatSwap(ctx, first.ID, second.ID, first.MemberID, second.MemberID)
	require.NoError(t, err)
	require.NoError(t, db.ExecuteSwap(ctx, swapID))

	// The regeneration replaces the whole range.
	_, err = sm.RegenerateSchedule(ctx, start, end)
	require.NoError(t, err)

	// The swap is still there.
	swap, err := db.GetHatSwapByID(ctx, swapID)
	require.NoError(t, err)
	assert.Equal(t, database.SwapStatusAccepted, swap.Status)

	// And so are the rows it owns, with the members the swap gave them.
	got, err := db.GetAssignmentByID(ctx, first.ID)
	require.NoError(t, err)
	assert.Equal(t, second.MemberID, got.MemberID, "the swapped row keeps the member the swap gave it")
	assert.True(t, got.IsSwapped)

	got, err = db.GetAssignmentByID(ctx, second.ID)
	require.NoError(t, err)
	assert.Equal(t, first.MemberID, got.MemberID)
	assert.True(t, got.IsSwapped)
}

// TestRegenerateSchedule_StillRebuildsTheOtherDays pins that the
// regeneration does what it says on the days no swap owns.
func TestRegenerateSchedule_StillRebuildsTheOtherDays(t *testing.T) {
	db, cleanup := setupFileTestDB(t)
	defer cleanup()

	ctx := context.Background()
	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	engine := NewEngine(db)
	sm := NewScheduleMaintenance(db)

	start := nextBusinessDay(t)
	end := start.AddDate(0, 0, 6)
	require.NoError(t, engine.GenerateSchedule(ctx, start, end))

	before, err := db.GetAssignmentsByDateRange(ctx, start.Format("2006-01-02"), end.Format("2006-01-02"))
	require.NoError(t, err)
	require.NotEmpty(t, before)

	beforeIDs := make(map[string]bool, len(before))
	for _, row := range before {
		beforeIDs[row.ID] = true
	}

	_, err = sm.RegenerateSchedule(ctx, start, end)
	require.NoError(t, err)

	after, err := db.GetAssignmentsByDateRange(ctx, start.Format("2006-01-02"), end.Format("2006-01-02"))
	require.NoError(t, err)
	assert.Len(t, after, len(before), "the regeneration keeps the days staffed")

	for _, row := range after {
		assert.False(t, beforeIDs[row.ID], "the regeneration replaces the rows of the days no swap owns")
	}
}
