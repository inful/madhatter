package notify

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	logchannel "github.com/inful/madhatter/internal/notify/channels/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLogChannel_ReceivesTheOutboxRow pins the delivery half of the
// log channel: with email switched off, the worker hands the outbox
// row to the log channel, which writes it to the server log.
//
// This is what "log-only mode" was supposed to mean. Before the fix
// the channel list was empty in that configuration, so no outbox row
// was written at all and the notification vanished without a trace.
func TestLogChannel_ReceivesTheOutboxRow(t *testing.T) {
	db, cleanup := setupNotifyDB(t)
	defer cleanup()
	ctx := context.Background()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	var logged bytes.Buffer
	ch := logchannel.New(slog.New(slog.NewTextHandler(&logged, nil)))

	r, err := NewRenderer("https://rota.example.com", nil)
	require.NoError(t, err)
	worker := NewWorker(db, NewStaticResolver(ch), OutboxConfig{
		PollInterval: time.Second,
		MaxAttempts:  3,
		BackoffBase:  time.Second,
	}, nil)
	notifier := NewChannelNotifier(db, dbRecipientResolver{db: db}, r, worker, []string{ChannelLog}, nil)

	notifier.LeaveApproved(ctx, LeaveEvent{
		ProposalID:   "leave-1",
		ProposerID:   memberID,
		ProposerName: "Alice",
		ActorName:    "Admin",
		StartDate:    "2026-09-01",
		EndDate:      "2026-09-02",
	})

	worker.drain(ctx)

	out := logged.String()
	assert.Contains(t, out, "notification (log channel)")
	assert.Contains(t, out, EventLeaveApproved)
	assert.Contains(t, out, "alice@example.com")

	// The row was delivered, so it is no longer pending.
	rows, err := db.ClaimDueOutboxEntries(ctx, 10, 60)
	require.NoError(t, err)
	assert.Empty(t, rows, "the row must be marked sent once the log channel took it")
}
