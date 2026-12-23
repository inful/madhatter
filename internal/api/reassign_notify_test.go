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

// TestServerReassignCovers_TellsTheColleagueItPutsOnDuty pins that
// the startup cover pass notifies.
//
// The pass runs on the server's own maintenance service: it owns the
// notifier, so a colleague it puts on duty is told. The startup hook
// used to build a service of its own — with no notifier — so a
// colleague was put on duty in silence.
func TestServerReassignCovers_TellsTheColleagueItPutsOnDuty(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()
	ctx := context.Background()

	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// The rota: Alice is on duty, and then she is away.
	day := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
	_, err = server.db.CreateRotaAssignment(ctx, day, aliceID, false, nil)
	require.NoError(t, err)
	_, err = server.db.CreateLeaveRecord(ctx, aliceID, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)

	_, err = server.ReassignCovers(ctx)
	require.NoError(t, err)

	// Bob is on duty for Alice, and he was told.
	rows, err := server.db.QueryContext(ctx,
		"SELECT event_kind FROM notification_outbox WHERE event_kind = ?", notify.EventCoverAssigned)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	assert.True(t, rows.Next(),
		"the colleague who was handed the duty must be told")
}
