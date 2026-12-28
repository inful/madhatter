package rota

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestOnDutyAround_CountsACoverTheSameWayOnBothSides pins that the
// two sides of the cover picker ask the same question.
//
// The day before was read from every assignment row, the original and
// the cover; the day after was read from the originals only. A
// colleague who merely covered yesterday was therefore penalized as if
// it were their own day, while a colleague who would cover tomorrow
// was not penalized at all.
//
// A cover is a duty day, and the rule the two sides implement is "no
// two duty days in a row", so both sides count them.
func TestOnDutyAround_CountsACoverTheSameWayOnBothSides(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	ids := seedTeam(t, ctx, db, []string{"Alice", "Bob", "Carol"})
	engine := NewEngine(db)

	// Tuesday: the day the picker is looking at.
	day := time.Date(2024, 1, 16, 0, 0, 0, 0, time.UTC)
	before := day.AddDate(0, 0, -1)
	after := day.AddDate(0, 0, 1)

	// Carol covers the day before; Bob covers the day after.
	_, err := db.CreateRotaAssignment(ctx, before.Format("2006-01-02"), ids[2], true, nil)
	require.NoError(t, err)
	_, err = db.CreateRotaAssignment(ctx, after.Format("2006-01-02"), ids[1], true, nil)
	require.NoError(t, err)

	busyBefore, busyAfter, err := engine.onDutyAround(ctx, day, nil)
	require.NoError(t, err)

	_, carolWasBefore := busyBefore[ids[2]]
	assert.True(t, carolWasBefore, "a colleague who covered yesterday was on duty yesterday")

	_, bobIsAfter := busyAfter[ids[1]]
	assert.True(t, bobIsAfter, "a colleague who covers tomorrow is on duty tomorrow")

	_, carolIsAfter := busyAfter[ids[2]]
	assert.False(t, carolIsAfter, "a colleague who covered yesterday is free tomorrow")
	_, bobWasBefore := busyBefore[ids[1]]
	assert.False(t, bobWasBefore, "a colleague who covers tomorrow was free yesterday")
}
