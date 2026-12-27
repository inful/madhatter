package rota

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/require"
)

// TestR2_RotationContinuesFromTheMemberWhoCovered pins the member
// anchor at the level the rule lives: the candidate for the next cover
// day is the member AFTER the one who covered, in the current list.
//
// The member list is alphabetical, so a colleague joining shifts every
// slot. A slot anchor reads the stored slot in the NEW list, where it
// names a different person: the rotation hands the day to whoever now
// holds that number instead of continuing from the colleague who
// covered. R1 already follows the member; R2 did not.
func TestR2_RotationContinuesFromTheMemberWhoCovered(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Charlie", "charlie@example.com", nil)
	require.NoError(t, err)

	engine := NewEngine(db)

	// Bob covered on Monday: the rotation remembers the member.
	monday := time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC)
	require.NoError(t, db.AdvanceCoverRotationState(ctx, monday, 1, bobID))

	// Aaron joins and sorts before everybody, so Bob's slot moves
	// from 1 to 2.
	_, err = db.AddTeamMember(ctx, "Aaron", "aaron@example.com", nil)
	require.NoError(t, err)
	members, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	require.Len(t, members, 4)

	// The candidate for Tuesday is the member after Bob's NEW slot:
	// [Aaron, Alice, Bob, Charlie] — Bob is at 2, so the candidate is
	// Charlie at 3. A slot anchor reads the stored slot (1), which now
	// means Alice, and lands on Bob at 2 — the member who covered.
	tuesday := monday.AddDate(0, 0, 1)
	candidate, err := engine.computeCoverRotationIndex(ctx, tuesday, members)
	require.NoError(t, err)
	require.Equal(t, 3, candidate,
		"the rotation must continue from the member who covered, not from the slot they held")
}

// TestR2Anchor_DoesNotMoveBackwards is the regression test for the
// fault where a leave that starts earlier than another moved the cover
// anchor backwards.
//
// The batch pass walks the leaves in start-date order. A leave that
// runs to the end of January leaves the anchor on its last cover day;
// a leave that starts in the middle of January and runs two days is
// walked next, and its covers moved the anchor back to those two days.
// Every day written after that derived from the older anchor, so the
// rota came out with a phase of its own.
//
// R1 has the guard ("the anchor is the last day written, in date
// order"); R2 did not.
func TestR2Anchor_DoesNotMoveBackwards(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	ids := map[string]string{}
	for _, name := range []string{"Alice", "Bob", "Charlie", "Dave", "Erin"} {
		id, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
		ids[name] = id
	}

	engine := NewEngine(db)
	maintenance := NewScheduleMaintenance(db)

	// A month of rota.
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2024, 1, 31, 0, 0, 0, 0, time.UTC)
	require.NoError(t, engine.GenerateSchedule(ctx, start, end))

	// Erin is away for most of January; Charlie for three days in the
	// middle of it. The original-HAT rotation comes round every five
	// working days, so Erin's absence needs a cover on Jan 5, 12, 19
	// and 26, and Charlie's on Jan 10.
	//
	// The batch pass walks the leaves in start-date order: Erin's
	// leave (Jan 5) first, so its covers leave the anchor on Jan 26,
	// and Charlie's leave (Jan 10) is walked next. Charlie's cover is
	// on Jan 10 — ten days older than the anchor — so writing it
	// would move the anchor back and every later day would derive
	// from that gap instead of from the day that was really last.
	erinLeave, err := db.CreateLeaveRecord(ctx, ids["Erin"], "2024-01-05", "2024-01-30", database.LeaveTypeLeave)
	require.NoError(t, err)
	charlieLeave, err := db.CreateLeaveRecord(ctx, ids["Charlie"], "2024-01-10", "2024-01-12", database.LeaveTypeLeave)
	require.NoError(t, err)

	// Act — the batch pass over both leaves.
	require.NoError(t, maintenance.HandleLeaveChange(ctx, erinLeave))
	require.NoError(t, maintenance.HandleLeaveChange(ctx, charlieLeave))

	// Assert — the anchor is the last cover day written, not a day
	// from the shorter leave that was walked afterwards.
	anchorDate, _, _, err := db.GetCoverRotationState(ctx)
	require.NoError(t, err)
	require.Equal(t, time.Date(2024, 1, 26, 0, 0, 0, 0, time.UTC), anchorDate.UTC(),
		"the cover anchor must point at the last cover day written, not move backwards")
}
