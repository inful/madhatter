package api

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/notify"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBuildNotifier_LogChannelDeliversWithoutEmail pins that a
// deployment with email switched off still delivers the notification.
//
// Before the fix the channel list was empty when email was off, so
// the notifier wrote no outbox row at all: no email, no log line, no
// error. The log channel is a real channel now, so the event is
// written to the outbox and the worker hands it to the log channel.
func TestBuildNotifier_LogChannelDeliversWithoutEmail(t *testing.T) {
	t.Setenv("NOTIFY_CHANNELS", "")
	t.Setenv("NOTIFY_EMAIL_ENABLED", "")

	tmpDir := t.TempDir()
	db, err := database.New(filepath.Join(tmpDir, "notify.db"))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	s := &Server{db: db}
	notifier, worker, err := s.buildNotifier(db)
	require.NoError(t, err)
	require.NotNil(t, worker)

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	notifier.LeaveApproved(ctx, notify.LeaveEvent{
		ProposalID:   "leave-1",
		ProposerID:   memberID,
		ProposerName: "Alice",
		ActorName:    "Admin",
		StartDate:    "2026-09-01",
		EndDate:      "2026-09-02",
	})

	rows, err := db.ClaimDueOutboxEntries(ctx, 10, 60)
	require.NoError(t, err)
	require.Len(t, rows, 1,
		"the notification must reach the outbox even with email switched off")
	assert.Equal(t, notify.ChannelLog, rows[0].Channel)
	assert.Equal(t, "alice@example.com", rows[0].Recipient)
	assert.Equal(t, notify.EventLeaveApproved, rows[0].EventKind)
}
