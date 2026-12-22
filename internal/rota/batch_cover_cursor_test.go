package rota

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/require"
)

// TestBatchCover_OverlappingLeavesDoNotCoverTwice is the regression
// test for the batch cover cursor that rewound on an overlapping
// leave.
//
// The batch pass walks the leaves in start-date order. A long leave
// leaves the cursor on its last cover day; the leave that overlaps it
// and starts later is walked next, and its cover days are older days.
// The cursor advanced by a date delta, so it walked BACKWARDS over
// them: the candidate for the overlapping leave's cover day became
// the member before the last coverer — a member who had already
// covered — and one member ended up on two days.
//
// The persisted anchor has always refused to move backwards. The
// in-memory cursor did not, so the batch and the ad-hoc path
// described different rotations for the same day.
func TestBatchCover_OverlappingLeavesDoNotCoverTwice(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	ids := map[string]string{}
	for _, name := range []string{"Alice", "Bob", "Charlie", "Dave", "Erin", "Frank"} {
		id, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
		ids[name] = id
	}

	engine := NewEngine(db)
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2024, 1, 31, 0, 0, 0, 0, time.UTC)
	require.NoError(t, engine.GenerateSchedule(ctx, start, end))

	// Erin is away for most of January; Dave for one day inside it.
	// The batch walks Erin's leave first (it starts earlier), so
	// Dave's cover day is walked after the cursor has reached the
	// last of Erin's cover days.
	erinLeave, err := db.CreateLeaveRecord(ctx, ids["Erin"], "2024-01-05", "2024-01-30", database.LeaveTypeLeave)
	require.NoError(t, err)
	daveLeave, err := db.CreateLeaveRecord(ctx, ids["Dave"], "2024-01-12", "2024-01-12", database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NotEmpty(t, erinLeave)
	require.NotEmpty(t, daveLeave)

	require.NoError(t, engine.AssignCoversForActiveLeaves(ctx))

	// Every cover day of the two leaves, and no member on two of
	// them: the rotation moves on by one member per cover, so the
	// covers of two overlapping leaves spread across the team.
	covered := map[string]string{}
	for _, date := range []string{"2024-01-05", "2024-01-12", "2024-01-15", "2024-01-23"} {
		memberID := getCoverMemberID(t, ctx, db, date)
		require.NotEmpty(t, memberID, "the rota needs a cover on %s", date)
		covered[date] = memberID
	}

	seenOn := map[string]string{}
	for _, date := range []string{"2024-01-05", "2024-01-12", "2024-01-15", "2024-01-23"} {
		memberID := covered[date]
		if other, twice := seenOn[memberID]; twice {
			require.Failf(t, "one member on two cover days",
				"%s covered both %s and %s", memberID, other, date)
		}
		seenOn[memberID] = date
	}
}

// TestBatchCoverCursor_AgreesWithThePersistedAnchor pins the batch
// cursor to the persisted anchor.
//
// The two leaves are the pair from TestR2Anchor_DoesNotMoveBackwards:
// Erin away for most of January, Charlie for three days inside it.
// The batch walks Erin's leave first, so Charlie's cover day is older
// than the last cover of Erin's leave.
//
// The persisted anchor refuses to move backwards over that day — the
// guard commitCoverRotationState has always had. The in-memory cursor
// did not, so after the pass the batch stood on Charlie's cover day
// while the persisted row still stood on Erin's last cover day: the
// two described different rotations, and the ad-hoc path picked a
// different member for the next cover than the batch would.
func TestBatchCoverCursor_AgreesWithThePersistedAnchor(t *testing.T) {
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
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2024, 1, 31, 0, 0, 0, 0, time.UTC)
	require.NoError(t, engine.GenerateSchedule(ctx, start, end))

	erinLeave, err := db.CreateLeaveRecord(ctx, ids["Erin"], "2024-01-05", "2024-01-30", database.LeaveTypeLeave)
	require.NoError(t, err)
	charlieLeave, err := db.CreateLeaveRecord(ctx, ids["Charlie"], "2024-01-10", "2024-01-12", database.LeaveTypeLeave)
	require.NoError(t, err)

	// Drive the batch pass leaf by leaf, the way
	// AssignCoversForActiveLeaves does. The public entry point
	// resets the cursor when it returns; the cursor is what this
	// test is about.
	engine.batchWalk.reset()
	_, err = engine.assignCoversForLeave(ctx, erinLeave, sourceBatch)
	require.NoError(t, err)
	_, err = engine.assignCoversForLeave(ctx, charlieLeave, sourceBatch)
	require.NoError(t, err)

	persistedDate, persistedIndex, persistedMember, err := db.GetCoverRotationState(ctx)
	require.NoError(t, err)

	require.Equal(t, persistedDate.UTC(), engine.batchWalk.lastDate.UTC(),
		"the batch cursor must not rewind past the persisted anchor")
	require.Equal(t, persistedIndex, engine.batchWalk.lastIndex,
		"the batch cursor and the persisted anchor must stand on the same member")
	require.Equal(t, persistedMember, engine.batchWalk.lastMemberID,
		"the batch cursor and the persisted anchor must stand on the same member")

	// The next cover day must get the same candidate from both.
	members, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	nextDay := persistedDate.AddDate(0, 0, 1)

	batchCandidate, err := engine.computeBatchRotationIndex(ctx, nextDay, members)
	require.NoError(t, err)
	adHocCandidate, err := engine.computeCoverRotationIndex(ctx, nextDay, members)
	require.NoError(t, err)
	require.Equal(t, adHocCandidate, batchCandidate,
		"the batch and the ad-hoc path must pick the same member for the next cover day")
}
