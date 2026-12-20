package web

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/require"
)

// TestHandler_Maintenance_TellsTheCoverColleague pins that the web
// handler's maintenance service — the one the leave approval path
// calls — tells the colleague who was handed the cover duty.
//
// The engine that fires the event is the one inside the maintenance
// service, so the handler's notifier has to be wired on the service.
func TestHandler_Maintenance_TellsTheCoverColleague(t *testing.T) {
	db, err := database.New(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	notifier := &configTestNotifier{}
	h, err := NewHandlerConfig(HandlerConfig{
		DB:             db,
		AuthManager:    &auth.AuthManager{},
		AuthMiddleware: &auth.Middleware{},
		Notifier:       notifier,
	})
	require.NoError(t, err)

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC()
	for start.Weekday() == time.Saturday || start.Weekday() == time.Sunday {
		start = start.AddDate(0, 0, 1)
	}
	_, err = h.maintenance.GenerateMissingDays(ctx, start, start.AddDate(0, 0, 6))
	require.NoError(t, err)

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

	require.NoError(t, h.maintenance.HandleLeaveChange(ctx, leaveID))

	require.Equal(t, 1, notifier.coverAssignedCalls,
		"the colleague who was handed the cover duty must be told")
}
