package cmd

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/api"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/notify"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRunCoverReassignment_TellsTheColleagueItPutsOnDuty pins that
// the startup hook notifies.
//
// The hook runs the cover reassignment on the server's own
// maintenance service: it owns the holiday checker and the notifier.
// The hook used to build a service of its own — with no notifier — so
// a colleague the pass put on duty was never told.
func TestRunCoverReassignment_TellsTheColleagueItPutsOnDuty(t *testing.T) {
	dbPath := migratedDBPath(t)
	db, err := database.New(dbPath)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Robin", "robin@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Sam", "sam@example.com", nil)
	require.NoError(t, err)

	// The rota: Alice is on duty, and then she is away.
	//
	// The day has to be a working day: the cover scheduler skips
	// weekends, so a leave on a Saturday never reaches the cover
	// insert and the colleague is never told.
	day := testutil.NextBusinessDay(time.Now().UTC().AddDate(0, 0, 7)).Format("2006-01-02")
	_, err = db.CreateRotaAssignment(ctx, day, aliceID, false, nil)
	require.NoError(t, err)
	_, err = db.CreateLeaveRecord(ctx, aliceID, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)

	server, err := api.NewServer(db, true)
	require.NoError(t, err)

	runCoverReassignment(ctx, server)

	rows, err := db.QueryContext(ctx,
		"SELECT event_kind FROM notification_outbox WHERE event_kind = ?", notify.EventCoverAssigned)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	assert.True(t, rows.Next(),
		"the colleague who was handed the duty must be told")
}
