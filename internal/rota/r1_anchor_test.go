package rota

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestR1RotationState_AdvancesWithTheSchedule pins the R1 anchor
// contract: after a schedule is generated, the R1 state holds the
// LAST date written — the anchor the next day continues from.
//
// Before migration 000030 the state table had no key, so every
// generated day appended a row and the keyless read ("SELECT ...
// LIMIT 1", no ORDER BY) returned the oldest one. The anchor never
// moved: the index for a new day was computed from the first date
// ever written, and the working-day count spanned that whole range
// — so the result depended on which holidays happened to be loaded
// when the day was computed.
func TestR1RotationState_AdvancesWithTheSchedule(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	engine := NewEngine(db)

	startDate := time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC)
	endDate := time.Date(2024, 1, 19, 0, 0, 0, 0, time.UTC)
	require.NoError(t, engine.GenerateSchedule(ctx, startDate, endDate))

	date, _, memberID, err := db.GetR1RotationState(ctx)
	require.NoError(t, err)
	assert.Equal(t, time.Date(2024, 1, 19, 0, 0, 0, 0, time.UTC), date.UTC(),
		"the R1 anchor must be the last date written, not the first")
	require.NotEmpty(t, memberID,
		"the anchor must remember who was on duty, not only their slot")

	rows, err := db.QueryContext(ctx, "SELECT COUNT(*) FROM r1_rotation_state")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	require.True(t, rows.Next())
	var count int
	require.NoError(t, rows.Scan(&count))
	assert.Equal(t, 1, count, "the state table holds one row, not one per generated day")
}

// TestR1Anchor_DoesNotMoveBackwards is the regression test for the
// fault where filling a gap in the middle of the schedule moved the R1
// anchor backwards.
//
// The anchor is the last day written, in date order. A gap left by a
// member who was deleted is an older day: writing it moved the
// anchor back to it, and every day written after that derived from
// the gap instead of from the day that was really last — the rota
// around the gap came out with a phase of its own.
func TestR1Anchor_DoesNotMoveBackwards(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ids := map[string]string{}
	for _, name := range []string{"Alice", "Bob", "Carol", "Dave", "Erin"} {
		id, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
		ids[name] = id
	}

	engine := NewEngine(db)
	maintenance := NewScheduleMaintenance(db)

	// A quarter of schedule: 2024-01-01 .. 2024-03-31.
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2024, 3, 31, 0, 0, 0, 0, time.UTC)
	require.NoError(t, engine.GenerateSchedule(ctx, start, end))

	anchorDate, _, _, err := db.GetR1RotationState(ctx)
	require.NoError(t, err)
	lastDay := time.Date(2024, 3, 29, 0, 0, 0, 0, time.UTC)
	require.Equal(t, lastDay, anchorDate.UTC(),
		"the anchor must point at the last day written")

	// Bob is deleted: his assignments cascade away and leave holes in
	// the middle of the schedule.
	require.NoError(t, db.DeleteTeamMember(ctx, ids["Bob"]))

	// The gaps are filled, the way the team-change handler does it.
	_, err = maintenance.GenerateMissingDays(ctx, start, end)
	require.NoError(t, err)

	afterDate, _, _, err := db.GetR1RotationState(ctx)
	require.NoError(t, err)
	require.Equal(t, anchorDate.UTC(), afterDate.UTC(),
		"filling a gap must not move the anchor backwards")

	// The holes are filled: every working day in the range has
	// somebody on duty.
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		assignments, err := db.GetAssignmentsByDate(ctx, d.Format("2006-01-02"))
		require.NoError(t, err)
		require.NotEmpty(t, assignments, "no assignment on %s", d.Format("2006-01-02"))
	}
}

// TestR1Anchor_AdvancesForward is the other half of the rule: the
// anchor still moves forward when a later day is written.
func TestR1Anchor_AdvancesForward(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupTestDB(t)
	defer cleanup()

	for _, name := range []string{"Alice", "Bob", "Carol"} {
		_, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
	}

	engine := NewEngine(db)
	maintenance := NewScheduleMaintenance(db)

	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2024, 1, 5, 0, 0, 0, 0, time.UTC)
	require.NoError(t, engine.GenerateSchedule(ctx, start, end))

	anchorDate, _, _, err := db.GetR1RotationState(ctx)
	require.NoError(t, err)
	require.Equal(t, time.Date(2024, 1, 5, 0, 0, 0, 0, time.UTC), anchorDate.UTC())

	// The next working day moves the anchor on. The schedule is
	// extended the way the maintenance job extends it: the days that
	// already have an assignment are left alone.
	_, err = maintenance.GenerateMissingDays(ctx, end, time.Date(2024, 1, 8, 0, 0, 0, 0, time.UTC))
	require.NoError(t, err)

	afterDate, _, _, err := db.GetR1RotationState(ctx)
	require.NoError(t, err)
	require.Equal(t, time.Date(2024, 1, 8, 0, 0, 0, 0, time.UTC), afterDate.UTC(),
		"the anchor must follow the last day written")
}
