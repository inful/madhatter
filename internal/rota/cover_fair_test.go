package rota

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/require"
)

// TestEngine_MultipleSeparateLeaves tests that cover assignments are fair
// across multiple separate leave instances (not multi-day leaves).
func TestEngine_MultipleSeparateLeaves(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	// Add 5 team members
	// Alice never covers here: the cover skips the people who are on
	// duty the day before or the day after.
	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	charlieID, err := db.AddTeamMember(ctx, "Charlie", "charlie@example.com", nil)
	require.NoError(t, err)
	daveID, err := db.AddTeamMember(ctx, "Dave", "dave@example.com", nil)
	require.NoError(t, err)
	eveID, err := db.AddTeamMember(ctx, "Eve", "eve@example.com", nil)
	require.NoError(t, err)

	engine := NewEngine(db)

	// Create schedule for January 2024 (multiple weeks)
	// Week 1: Alice(Mon), Bob(Tue), Charlie(Wed), Dave(Thu), Eve(Fri)
	// Week 2: Alice(Mon), Bob(Tue), Charlie(Wed), Dave(Thu), Eve(Fri)
	// Week 3: Alice(Mon), Bob(Tue), Charlie(Wed), Dave(Thu), Eve(Fri)
	startDate := time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC) // Monday
	endDate := time.Date(2024, 1, 26, 0, 0, 0, 0, time.UTC)   // Friday 2 weeks later
	err = engine.GenerateSchedule(ctx, startDate, endDate)
	require.NoError(t, err)

	// Scenario: Bob takes leave on 3 separate occasions throughout the schedule
	// Create leaves in chronological order to test proper cover rotation

	// Leave 1: Tuesday Jan 16 (Bob's scheduled day)
	leave1ID, err := db.CreateLeaveRecord(ctx, bobID, "2024-01-16", "2024-01-16", database.LeaveTypeLeave)
	require.NoError(t, err)
	err = engine.AssignCoversForLeave(ctx, leave1ID)
	require.NoError(t, err)

	// Leave 2: Wednesday Jan 17 (Charlie's scheduled day) - happens AFTER Bob's first leave
	leave2ID, err := db.CreateLeaveRecord(ctx, charlieID, "2024-01-17", "2024-01-17", database.LeaveTypeLeave)
	require.NoError(t, err)
	err = engine.AssignCoversForLeave(ctx, leave2ID)
	require.NoError(t, err)

	// Leave 3: Tuesday Jan 23 (Bob's scheduled day again) - happens AFTER the above leaves
	leave3ID, err := db.CreateLeaveRecord(ctx, bobID, "2024-01-23", "2024-01-23", database.LeaveTypeLeave)
	require.NoError(t, err)
	err = engine.AssignCoversForLeave(ctx, leave3ID)
	require.NoError(t, err)

	// Get team members to map IDs to names
	members, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	memberNames := make(map[string]string)
	for _, m := range members {
		memberNames[m.ID] = m.Name
	}

	// Get all cover assignments
	assignments1, err3 := db.GetAssignmentsByDate(ctx, "2024-01-16")
	require.NoError(t, err3)
	assignments3, err4 := db.GetAssignmentsByDate(ctx, "2024-01-17")
	require.NoError(t, err4)
	assignments4, err5 := db.GetAssignmentsByDate(ctx, "2024-01-23")
	require.NoError(t, err5)

	// Find cover members
	var cover1, cover2, cover3 string
	for _, a := range assignments1 {
		if a.IsCover {
			cover1 = a.MemberID
		}
	}
	for _, a := range assignments3 {
		if a.IsCover {
			cover2 = a.MemberID
		}
	}
	for _, a := range assignments4 {
		if a.IsCover {
			cover3 = a.MemberID
		}
	}

	t.Logf("Cover 1 (Jan 16, Bob out): %s", memberNames[cover1])
	t.Logf("Cover 2 (Jan 17, Charlie out): %s", memberNames[cover2])
	t.Logf("Cover 3 (Jan 23, Bob out again): %s", memberNames[cover3])

	// Expected covers. The cover rotation is a persisted state
	// (last_date, last_index) that records the slot of the person
	// who actually covered. The state advances by one slot per
	// working day relative to its last value, and the cover skips the
	// people who are on duty on the day before or the day after — a
	// cover next to somebody's own day is two days on duty running:
	//   Jan 16 → candidate 0 → Alice is on duty on Jan 15 → skipped
	//     → Bob is on leave → skipped → Dave covers
	//     → state committed at (Jan 16, 3)
	//   Jan 17 → candidate 3 + 1 = 4 → Eve (only Charlie is on leave) covers
	//     → state committed at (Jan 17, 4)
	//   Jan 23 → candidate 4 + 4 = 8 mod 5 = 3 → Dave covers
	// The rotation wraps after a full team cycle (5 working days), so
	// the same person may legitimately cover two non-consecutive leaves.
	// The key property the test guards is that the rotation *advances*
	// across leaves — it does not always return the same person.
	require.Equal(t, daveID, cover1, "First cover (Jan 16, Bob out) should be Dave: Alice is on duty the day before")
	require.Equal(t, eveID, cover2, "Second cover (Jan 17, Charlie out) should be Eve (state advanced to slot 4)")
	require.Equal(t, daveID, cover3, "Third cover (Jan 23, Bob out again) should be Dave (rotation wrapped after 5 working days)")

	// Test would fail if the same person is always chosen for cover
	// on every new leave (the old DB-anchored bug).
}

// TestEngine_CoverRotationAcrossMultipleMembers tests that when different people
// take leave, the cover rotation is fair and doesn't always pick the same person.
func TestEngine_CoverRotationAcrossMultipleMembers(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	// Add 4 team members
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	charlieID, err := db.AddTeamMember(ctx, "Charlie", "charlie@example.com", nil)
	require.NoError(t, err)
	daveID, err := db.AddTeamMember(ctx, "Dave", "dave@example.com", nil)
	require.NoError(t, err)

	engine := NewEngine(db)

	// Create schedule for 2 weeks
	startDate := time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC) // Monday
	endDate := time.Date(2024, 1, 26, 0, 0, 0, 0, time.UTC)   // Friday
	err = engine.GenerateSchedule(ctx, startDate, endDate)
	require.NoError(t, err)

	// Alice takes leave on Mon Jan 15 (her day)
	leaveAlice1, err := db.CreateLeaveRecord(ctx, aliceID, "2024-01-15", "2024-01-15", database.LeaveTypeLeave)
	require.NoError(t, err)
	err = engine.AssignCoversForLeave(ctx, leaveAlice1)
	require.NoError(t, err)

	// Bob takes leave on Tue Jan 16 (his day)
	leaveBob1, err := db.CreateLeaveRecord(ctx, bobID, "2024-01-16", "2024-01-16", database.LeaveTypeLeave)
	require.NoError(t, err)
	err = engine.AssignCoversForLeave(ctx, leaveBob1)
	require.NoError(t, err)

	// Charlie takes leave on Wed Jan 17 (his day)
	leaveCharlie1, err := db.CreateLeaveRecord(ctx, charlieID, "2024-01-17", "2024-01-17", database.LeaveTypeLeave)
	require.NoError(t, err)
	err = engine.AssignCoversForLeave(ctx, leaveCharlie1)
	require.NoError(t, err)

	// Alice takes leave again on Mon Jan 22
	leaveAlice2, err := db.CreateLeaveRecord(ctx, aliceID, "2024-01-22", "2024-01-22", database.LeaveTypeLeave)
	require.NoError(t, err)
	err = engine.AssignCoversForLeave(ctx, leaveAlice2)
	require.NoError(t, err)

	// Get all cover assignments
	covers := make(map[string]string) // date -> coverID
	memberNames := map[string]string{
		aliceID:   "Alice",
		bobID:     "Bob",
		charlieID: "Charlie",
		daveID:    "Dave",
	}

	for _, date := range []string{"2024-01-15", "2024-01-16", "2024-01-17", "2024-01-22"} {
		assignments, err := db.GetAssignmentsByDate(ctx, date)
		require.NoError(t, err)
		for _, a := range assignments {
			if a.IsCover {
				covers[date] = a.MemberID
			}
		}
	}

	t.Logf("Cover for Alice (Jan 15): %s", memberNames[covers["2024-01-15"]])
	t.Logf("Cover for Bob (Jan 16): %s", memberNames[covers["2024-01-16"]])
	t.Logf("Cover for Charlie (Jan 17): %s", memberNames[covers["2024-01-17"]])
	if cover, ok := covers["2024-01-22"]; ok {
		t.Logf("Cover for Alice (Jan 22): %s", memberNames[cover])
	} else {
		t.Log("No cover on Jan 22 because Alice was not scheduled")
	}

	// Expected covers. The cover rotation is a persisted state
	// (last_date, last_index) that records the slot of the person
	// who actually covered. The state advances by one slot per
	// working day relative to its last committed value, and the cover
	// skips the people who are on duty on the day before or the day
	// after — a cover next to somebody's own day is two days on duty
	// running:
	//   Jan 15 → candidate 0 (fresh state) → Alice on leave → Bob is
	//     on the rota on Jan 16 → skipped → Charlie covers
	//     → state committed at (Jan 15, 2)
	//   Jan 16 → candidate 2 + 1 = 3 → Dave (only Bob is on leave) covers
	//     → state committed at (Jan 16, 3)
	//   Jan 17 → candidate 3 + 1 = 4 mod 4 = 0 → Alice (only Charlie is
	//     on leave) covers → state committed at (Jan 17, 0)
	//   Jan 22 → Alice on leave, but R1 is Bob (not on leave), so no cover.
	require.Equal(t, charlieID, covers["2024-01-15"], "Charlie should cover: Bob is on the rota the next day")
	require.Equal(t, daveID, covers["2024-01-16"], "Dave should cover (candidate slot 3 from the Jan 15 state + 1 working day)")
	require.Equal(t, aliceID, covers["2024-01-17"], "Alice should cover (candidate slot 0 from the Jan 16 state + 1 working day)")
	require.NotContains(t, covers, "2024-01-22", "No cover should be created when leave member was not scheduled")
}
