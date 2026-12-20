package rota

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/notify"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingNotifySink records the production cover events the adapter
// forwards. It stands in for notify.Notifier, which is the shape the
// application wires.
type recordingNotifySink struct {
	events []notify.CoverEvent
}

func (r *recordingNotifySink) CoverAssigned(_ context.Context, e notify.CoverEvent) {
	r.events = append(r.events, e)
}

// TestCoverNotifierAdapter_TranslatesTheEvent pins the translation
// from the engine's local CoverEvent to the production notify.CoverEvent.
// The two live in different packages to keep the import graph acyclic,
// so the field-by-field mapping is the seam where a field could be
// dropped.
func TestCoverNotifierAdapter_TranslatesTheEvent(t *testing.T) {
	t.Parallel()

	sink := &recordingNotifySink{}
	adapter := NewCoverNotifier(sink)

	adapter.CoverAssigned(context.Background(), CoverEvent{
		LeaveID:         "leave-1",
		LeaveMemberID:   "member-1",
		LeaveMemberName: "Alice",
		CoverMemberID:   "member-2",
		CoverMemberName: "Bob",
		StartDate:       "2026-03-02",
		EndDate:         "2026-03-04",
		ResolvedBy:      "leave",
	})

	require.Len(t, sink.events, 1)
	assert.Equal(t, notify.CoverEvent{
		LeaveID:         "leave-1",
		LeaveMemberID:   "member-1",
		LeaveMemberName: "Alice",
		CoverMemberID:   "member-2",
		CoverMemberName: "Bob",
		StartDate:       "2026-03-02",
		EndDate:         "2026-03-04",
		ResolvedBy:      "leave",
	}, sink.events[0])
}

// TestScheduleMaintenance_HandleLeaveChange_FiresCoverAssigned pins the
// cover notification on the path that matters: the admin approves a
// leave, the colleague is handed the cover duty, and the colleague is
// told.
//
// The engine that fires the event is the one inside the maintenance
// service, so the notifier has to be wired on the service — wiring it
// on some other engine leaves the notification silent.
func TestScheduleMaintenance_HandleLeaveChange_FiresCoverAssigned(t *testing.T) {
	db, cleanup := setupFileTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)

	engine := NewEngine(db)
	sm := NewScheduleMaintenance(db)
	notifier := &recordingCoverNotifier{}
	sm.SetNotifier(notifier)

	start := time.Now().UTC()
	for start.Weekday() == time.Saturday || start.Weekday() == time.Sunday {
		start = start.AddDate(0, 0, 1)
	}
	require.NoError(t, engine.GenerateSchedule(ctx, start, start.AddDate(0, 0, 6)))

	rows, err := db.GetAssignmentsByDateRange(ctx,
		start.Format("2006-01-02"), start.AddDate(0, 0, 6).Format("2006-01-02"))
	require.NoError(t, err)
	aliceDay := ""
	for _, row := range rows {
		if row.MemberID == aliceID && !row.IsCover {
			aliceDay = row.Date
			break
		}
	}
	require.NotEmpty(t, aliceDay, "Alice must be on duty on one of the generated days")

	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, aliceDay, aliceDay, database.LeaveTypeLeave)
	require.NoError(t, err)

	require.NoError(t, sm.HandleLeaveChange(ctx, leaveID))

	notifier.mu.Lock()
	defer notifier.mu.Unlock()
	require.NotEmpty(t, notifier.events,
		"the colleague who was handed the cover duty must be told")
	for _, e := range notifier.events {
		assert.Equal(t, "Alice", e.LeaveMemberName)
		assert.NotEmpty(t, e.CoverMemberID)
		assert.Equal(t, aliceDay, e.StartDate)
	}
}
