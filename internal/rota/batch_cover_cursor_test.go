package rota

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/require"
)

// TestBatchCover_OverlappingLeaveSpreadsAcrossTheTeam is the
// regression test for the batch cover cursor that stood still.
//
// The batch pass walks the leaves in start-date order. A long leave
// leaves the cursor on its last cover day; the leave that overlaps it
// and starts later is walked next, and its cover days are older days.
//
// The cursor used to refuse to move backwards over those older days:
// it kept the member it already stood on, so every cover day of the
// overlapping leave got the SAME member — one colleague covered the
// whole absence. Before that fix the cursor walked backwards instead,
// which spread the covers but left the cursor and the persisted
// anchor describing different rotations.
//
// The rotation is a sequence: one member per cover. The covers of an
// overlapping leave must land on different people, like every other
// leave.
func TestBatchCover_OverlappingLeaveSpreadsAcrossTheTeam(t *testing.T) {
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

	// Alice is away for most of January; Bob for a stretch inside it.
	// The batch walks Alice's leave first (it starts earlier), so
	// Bob's cover days are older than the last of Alice's.
	_, err := db.CreateLeaveRecord(ctx, ids["Alice"], "2024-01-05", "2024-01-30", database.LeaveTypeLeave)
	require.NoError(t, err)
	_, err = db.CreateLeaveRecord(ctx, ids["Bob"], "2024-01-08", "2024-01-26", database.LeaveTypeLeave)
	require.NoError(t, err)

	require.NoError(t, engine.AssignCoversForActiveLeaves(ctx))

	// Every cover day of Bob's leave, and more than one colleague on
	// them: one person must not cover a whole absence.
	covers := coverDaysFor(t, ctx, db, ids["Bob"], "2024-01-08", "2024-01-26")
	require.GreaterOrEqual(t, len(covers), 2,
		"Bob's leave must have at least two cover days, or this test proves nothing")

	coverers := map[string]struct{}{}
	for _, day := range covers {
		coverID := getCoverMemberID(t, ctx, db, day)
		require.NotEmpty(t, coverID, "the rota needs a cover on %s", day)
		coverers[coverID] = struct{}{}
	}
	require.Greater(t, len(coverers), 1,
		"the covers of the overlapping leave must not all land on the same colleague")
}

// coverDaysFor returns the dates in [from, to] on which memberID is
// the HAT and somebody covers for them.
func coverDaysFor(t *testing.T, ctx context.Context, db *database.DB, memberID, from, to string) []string {
	t.Helper()
	first, err := time.Parse("2006-01-02", from)
	require.NoError(t, err)
	last, err := time.Parse("2006-01-02", to)
	require.NoError(t, err)

	var days []string
	for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
		date := d.Format("2006-01-02")
		assignments, err := db.GetAssignmentsByDate(ctx, date)
		require.NoError(t, err)
		hat, covered := false, false
		for _, a := range assignments {
			if a.IsCover {
				covered = true
				continue
			}
			if a.MemberID == memberID {
				hat = true
			}
		}
		if hat && covered {
			days = append(days, date)
		}
	}
	return days
}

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

// TestBatchCoverCursor_AnchorKeepsTheNewestCover pins what the
// persisted anchor holds after a batch pass.
//
// The two leaves are the pair from TestR2Anchor_DoesNotMoveBackwards:
// Erin away for most of January, Charlie for three days inside it.
// The batch walks Erin's leave first, so Charlie's cover days are
// older than the last cover of Erin's leave.
//
// The anchor is the rotation the ad-hoc path reads, and it refuses to
// move backwards: it holds the NEWEST cover of the pass, not the last
// one the pass walked. The batch's own cursor is the pass's sequence
// and stands on the cover it walked last, so the two are not the same
// thing — and they do not have to be: the cursor is the pass's
// working state, the anchor is what the next cover continues from.
//
// The test used to claim that the two stand on the same member. That
// only held on an empty database: in a real installation the server
// fills the rota 14 days ahead, so the anchor stands ahead of the
// batch's oldest cover, and the claim was false.
func TestBatchCoverCursor_AnchorKeepsTheNewestCover(t *testing.T) {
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

	// The newest cover of the pass: the anchor stands on it, with the
	// member who covered that day.
	newest, newestCover := "", ""
	for d := 1; d <= 31; d++ {
		date := time.Date(2024, 1, d, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
		cover := getCoverMemberID(t, ctx, db, date)
		if cover == "" {
			continue
		}
		newest, newestCover = date, cover
	}
	require.NotEmpty(t, newest, "the pass must have assigned covers")

	require.Equal(t, newest, persistedDate.UTC().Format("2006-01-02"),
		"the anchor must hold the newest cover of the pass")
	require.Equal(t, newestCover, persistedMember,
		"the anchor must hold the member who covered that day")
	require.Equal(t, persistedIndex, engine.findMemberIndex(membersOf(t, ctx, db), persistedMember),
		"the anchor's slot must be the slot of the member who covered")
}

// TestBatchCover_IsIdempotent pins that the pass is a function of the
// leave set and the team: running it again leaves the same covers.
//
// The pass walks the leaves in a fixed order from a clean cursor, so
// the covers it assigns do not depend on what an earlier pass left
// behind. A pass that shifted the rotation every time it ran would
// move the rota's covers on every page load.
func TestBatchCover_IsIdempotent(t *testing.T) {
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

	_, err := db.CreateLeaveRecord(ctx, ids["Alice"], "2024-01-05", "2024-01-30", database.LeaveTypeLeave)
	require.NoError(t, err)
	_, err = db.CreateLeaveRecord(ctx, ids["Bob"], "2024-01-08", "2024-01-26", database.LeaveTypeLeave)
	require.NoError(t, err)

	require.NoError(t, engine.AssignCoversForActiveLeaves(ctx))
	first := coversByDate(t, ctx, db)

	require.NoError(t, engine.AssignCoversForActiveLeaves(ctx))
	second := coversByDate(t, ctx, db)

	require.Equal(t, first, second, "a second pass must not move the covers")
}

// coversByDate returns the cover on every date that has one.
func coversByDate(t *testing.T, ctx context.Context, db *database.DB) map[string]string {
	t.Helper()
	covers := map[string]string{}
	for d := 1; d <= 31; d++ {
		date := time.Date(2024, 1, d, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
		cover := getCoverMemberID(t, ctx, db, date)
		if cover != "" {
			covers[date] = cover
		}
	}
	return covers
}

// membersOf returns the active team members.
func membersOf(t *testing.T, ctx context.Context, db *database.DB) []database.TeamMember {
	t.Helper()
	members, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	return members
}
