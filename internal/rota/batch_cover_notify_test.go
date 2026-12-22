package rota

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBatchCover_TellsTheMemberWhoLostTheDay pins that a colleague
// whose duty moved is told.
//
// The batch pass re-points a cover when the rotation's candidate for
// the day differs from the colleague already covering it — the
// rotation doing its job. The pass only ever notified the member who
// GAINED the day: the colleague who lost it was never told, and their
// own calendar still showed them on duty.
//
// The trigger is a leave that sorts earlier in the walk: the pass
// starts from a clean cursor, so an earlier leave shifts the
// candidates of the leaves after it.
func TestBatchCover_TellsTheMemberWhoLostTheDay(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	ids := map[string]string{}
	for _, name := range []string{"Alice", "Bob", "Carol", "Dave"} {
		id, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
		ids[name] = id
	}

	engine := NewEngine(db)
	notifier := &recordingCoverNotifier{}
	engine.SetNotifier(notifier)

	require.NoError(t, engine.GenerateSchedule(ctx,
		time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2024, 1, 31, 0, 0, 0, 0, time.UTC)))

	// Alice is away for most of January: the covers land on the team.
	_, err := db.CreateLeaveRecord(ctx, ids["Alice"], "2024-01-08", "2024-01-30", database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, engine.AssignCoversForActiveLeaves(ctx))

	firstCovers := coverHolders(t, ctx, db)
	require.NotEmpty(t, firstCovers, "the leave must have covers")

	// A leave that sorts BEFORE Alice's and has a cover of its own:
	// the clean cursor starts elsewhere, so the candidates for Alice's
	// days move.
	_, err = db.CreateLeaveRecord(ctx, ids["Carol"], "2024-01-02", "2024-01-20", database.LeaveTypeLeave)
	require.NoError(t, err)

	notifier.mu.Lock()
	notifier.events = nil
	notifier.mu.Unlock()

	require.NoError(t, engine.AssignCoversForActiveLeaves(ctx))

	secondCovers := coverHolders(t, ctx, db)
	assert.NotEqual(t, firstCovers, secondCovers,
		"the covers must have moved for this test to mean anything")

	// Somebody lost a day, and they were told.
	notifier.mu.Lock()
	defer notifier.mu.Unlock()

	moved := 0
	for _, e := range notifier.events {
		if e.ResolvedBy == "cover_moved" {
			moved++
			assert.NotEmpty(t, e.CoverMemberName,
				"the member who lost a day must be named")
			assert.NotEmpty(t, e.StartDate)
		}
	}
	assert.Positive(t, moved,
		"the member whose cover moved must be notified")
}

// coverHolders returns the members who cover, with the days they
// covered.
func coverHolders(t *testing.T, ctx context.Context, db *database.DB) map[string][]string {
	t.Helper()
	holders := map[string][]string{}
	for d := 1; d <= 31; d++ {
		date := time.Date(2024, 1, d, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
		assignments, err := db.GetAssignmentsByDate(ctx, date)
		require.NoError(t, err)
		for _, a := range assignments {
			if !a.IsCover {
				continue
			}
			holders[a.MemberID] = append(holders[a.MemberID], date)
		}
	}
	return holders
}
