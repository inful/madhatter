package rota

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/require"
)

// TestReassignCovers_TellsAColleagueAboutASharedDayOnce pins that a
// colleague is told once about a day two leaves share.
//
// Two leaves that overlap put the same colleague on the shared day:
// the day is in both leaves' cover maps, so the pass that reports the
// changed covers sees the same change twice — once per leave — and
// the colleague gets two "you are covering on that day" mails.
//
// The batch pass that assigns the covers has a "told already" set for
// exactly this (see unseenDays). The reassign pass — the one that
// runs on every deploy, and the one that tells the colleagues — did
// not, so the duplicate was invisible until the pass was given a
// notifier.
func TestReassignCovers_TellsAColleagueAboutASharedDayOnce(t *testing.T) {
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
	sm := NewScheduleMaintenance(db)
	notifier := &recordingCoverNotifier{}
	sm.SetNotifier(notifier)

	require.NoError(t, engine.GenerateSchedule(ctx,
		time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2024, 1, 31, 0, 0, 0, 0, time.UTC)))

	// Alice is away for the first half of January: the covers land on
	// the team.
	_, err := db.CreateLeaveRecord(ctx, ids["Alice"], "2024-01-02", "2024-01-20", database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, engine.AssignCoversForActiveLeaves(ctx))

	// A second leave that overlaps Alice's and sorts after hers. The
	// days the two share carry one cover, and the second leave's pass
	// moves it — so the move is in both leaves' diffs.
	_, err = db.CreateLeaveRecord(ctx, ids["Carol"], "2024-01-08", "2024-01-30", database.LeaveTypeLeave)
	require.NoError(t, err)

	notifier.mu.Lock()
	notifier.events = nil
	notifier.mu.Unlock()

	_, err = sm.ReassignCovers(ctx)
	require.NoError(t, err)

	notifier.mu.Lock()
	defer notifier.mu.Unlock()
	require.NotEmpty(t, notifier.events,
		"the pass must have moved a cover for this test to mean anything")

	// No colleague is told twice about the same day.
	told := map[string]string{}
	for _, e := range notifier.events {
		for _, day := range daysBetween(e.StartDate, e.EndDate) {
			key := e.CoverMemberID + "|" + day
			if first, dup := told[key]; dup {
				t.Errorf("the colleague was told twice about %s — once for leave %s, once for leave %s",
					day, first, e.LeaveID)
				continue
			}
			told[key] = e.LeaveID
		}
	}
}

// daysBetween returns every day from start to end, both included.
func daysBetween(start, end string) []string {
	from, err := time.Parse("2006-01-02", start)
	if err != nil {
		return nil
	}
	to, err := time.Parse("2006-01-02", end)
	if err != nil {
		return nil
	}
	var days []string
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		days = append(days, d.Format("2006-01-02"))
	}
	return days
}
