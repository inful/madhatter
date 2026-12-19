package rota

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestEngine_MemberJoiningDoesNotDoubleATurn pins the member anchor.
//
// The rotation follows the member who was on duty, not a slot number
// in the alphabetical list. A colleague joining used to shift every
// slot, and the person on duty the day before the join was the person
// on duty the day after it — two HAT days in a row. With the member
// anchor, a roster change is a no-op for the rotation.
func TestEngine_MemberJoiningDoesNotDoubleATurn(t *testing.T) {
	// Arrange — four members, a rota up to the end of June.
	ctx := context.Background()
	db, cleanup := setupTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	charlieID, err := db.AddTeamMember(ctx, "Charlie", "charlie@example.com", nil)
	require.NoError(t, err)
	daveID, err := db.AddTeamMember(ctx, "Dave", "dave@example.com", nil)
	require.NoError(t, err)

	engine := NewEngine(db)
	from := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2024, 6, 28, 0, 0, 0, 0, time.UTC)
	require.NoError(t, engine.GenerateSchedule(ctx, from, to))

	// Aaron sorts before everybody else, so every slot shifts.
	aaronID, err := db.AddTeamMember(ctx, "Aaron", "aaron@example.com", nil)
	require.NoError(t, err)

	// Act — the rota continues into July.
	july := time.Date(2024, 7, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, engine.GenerateSchedule(ctx, july, time.Date(2024, 7, 5, 0, 0, 0, 0, time.UTC)))

	// Assert — nobody is on duty two working days in a row, and the
	// newcomer gets a turn straight away.
	names := map[string]string{
		aliceID: "Alice", bobID: "Bob", charlieID: "Charlie",
		daveID: "Dave", aaronID: "Aaron",
	}
	previous := ""
	aaronDuties := 0
	for d := time.Date(2024, 6, 24, 0, 0, 0, 0, time.UTC); !d.After(time.Date(2024, 7, 5, 0, 0, 0, 0, time.UTC)); d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		assignments, err := db.GetAssignmentsByDate(ctx, d.Format("2006-01-02"))
		require.NoError(t, err)
		require.Len(t, assignments, 1, "the rota must have one assignment for %s", d.Format("2006-01-02"))

		name := names[assignments[0].MemberID]
		require.NotEqual(t, previous, name,
			"%s is on duty the day after %s — two days in a row", name, previous)
		if name == "Aaron" {
			aaronDuties++
		}
		previous = name
	}
	require.Positive(t, aaronDuties, "the newcomer gets a turn straight away")
}
