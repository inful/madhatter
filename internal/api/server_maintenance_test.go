package api

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/notify"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestServer_NewScheduleMaintenance_IsShared pins that the server
// builds its maintenance service once.
//
// The service owns the engine, and with it the rotation cursor and the
// lock that serializes the cover passes. A fresh service per request
// meant two concurrent API leave edits ran two unsynchronized cover
// passes, and the cover that survived was whichever pass wrote last.
func TestServer_NewScheduleMaintenance_IsShared(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	first := server.newScheduleMaintenance()
	second := server.newScheduleMaintenance()
	assert.Same(t, first, second,
		"the maintenance service is built once per server")
}

// TestServer_Maintenance_TellsTheCoverColleague pins the cover
// notification on the API's leave path: the colleague who is handed the
// cover duty is told, because the notifier is wired on the engine
// inside the maintenance service.
func TestServer_Maintenance_TellsTheCoverColleague(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = server.db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC()
	for start.Weekday() == time.Saturday || start.Weekday() == time.Sunday {
		start = start.AddDate(0, 0, 1)
	}
	require.NoError(t, server.engine.GenerateSchedule(ctx, start, start.AddDate(0, 0, 6)))

	rows, err := server.db.GetAssignmentsByDateRange(ctx,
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

	leaveID, err := server.db.CreateLeaveRecord(ctx, aliceID, aliceDay, aliceDay, database.LeaveTypeLeave)
	require.NoError(t, err)

	require.NoError(t, server.newScheduleMaintenance().HandleLeaveChange(ctx, leaveID))

	outbox, err := server.db.QueryContext(ctx,
		"SELECT event_kind FROM notification_outbox WHERE event_kind = ?", notify.EventCoverAssigned)
	require.NoError(t, err)
	defer func() {
		_ = outbox.Close()
	}()
	require.True(t, outbox.Next(),
		"the colleague who was handed the cover duty must be told")
}
