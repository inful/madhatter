package rota

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/require"
)

// TestCoverSplit_IndependentOfRequestOrder is the regression test for
// the bug where the split of the cover work was decided by the order
// the leave requests happened to be processed in.
//
// The cover rotation is a sequence: the candidate for a cover day is
// the member after the one who covered the previous cover day. With a
// single shared counter, the second leave processed picked up wherever
// the first one left off — so approving the same two leaves in the
// opposite order moved the cover work around.
//
// The pass now walks the whole active leave set in a defined order
// (start date, then member), so the result is a function of the rota.
//
// The team is eight strong and the window is one rotation long, so
// the member who covers a day is decided by the rotation candidate
// and not by the "nobody covers next to their own day" rule.
func TestCoverSplit_IndependentOfRequestOrder(t *testing.T) {
	aliceFirst := coverSplitForOrder(t, []string{"alice", "dave"})
	daveFirst := coverSplitForOrder(t, []string{"dave", "alice"})

	require.Equal(t, aliceFirst, daveFirst,
		"the covers must not depend on the order the leave requests arrived in")

	// The covers must exist at all — a pass that assigned nobody
	// would satisfy the equality above.
	require.NotEmpty(t, aliceFirst)
}

// coverSplitForOrder builds a rota with two colleagues on leave and
// processes the two leave requests in the given order. It returns the
// name of the cover member for each day that has one.
func coverSplitForOrder(t *testing.T, order []string) map[string]string {
	t.Helper()
	ctx := context.Background()
	db, cleanup := setupTestDB(t)
	defer cleanup()

	memberIDs := map[string]string{}
	for _, name := range []string{"Alice", "Bob", "Carol", "Dave", "Erin", "Frank", "Grace", "Heidi"} {
		id, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
		memberIDs[name] = id
	}

	engine := NewEngine(db)
	maintenance := NewScheduleMaintenance(db)

	// Eight working days: Mon Jan 1 .. Thu Jan 11, 2024. R1 walks
	// the members in turn, so Alice is rostered on Jan 1 and Dave on
	// Jan 4 — four days apart, so neither is on duty next door to
	// the other's leave.
	startDate := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	endDate := time.Date(2024, 1, 11, 0, 0, 0, 0, time.UTC)
	require.NoError(t, engine.GenerateSchedule(ctx, startDate, endDate))

	// Each colleague is on leave on the day they are rostered, so
	// each of those days needs a cover.
	aliceLeave, err := db.CreateLeaveRecord(ctx, memberIDs["Alice"], "2024-01-01", "2024-01-01", database.LeaveTypeLeave)
	require.NoError(t, err)
	daveLeave, err := db.CreateLeaveRecord(ctx, memberIDs["Dave"], "2024-01-04", "2024-01-04", database.LeaveTypeLeave)
	require.NoError(t, err)

	leaveIDs := map[string]string{"alice": aliceLeave, "dave": daveLeave}
	for _, who := range order {
		require.NoError(t, maintenance.HandleLeaveChange(ctx, leaveIDs[who]))
	}

	members, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	names := map[string]string{}
	for _, m := range members {
		names[m.ID] = m.Name
	}

	covers := map[string]string{}
	for _, date := range []string{"2024-01-01", "2024-01-04"} {
		covers[date] = names[getCoverMemberID(t, ctx, db, date)]
	}
	return covers
}
