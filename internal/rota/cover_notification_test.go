package rota

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
