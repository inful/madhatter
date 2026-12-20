package notify

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/inful/madhatter/internal/database"
)

// TestBuildChannelNotifier_RejectsAnUnusableConfig pins that the
// shared builder refuses a configuration that cannot deliver.
//
// The CLI and the server both build their notifier here. A builder
// that returned a notifier for a broken config would let the CLI
// report "approved" while the notification went nowhere.
func TestBuildChannelNotifier_RejectsAnUnusableConfig(t *testing.T) {
	db, cleanup := setupNotifyDB(t)
	defer cleanup()

	cfg := Config{
		EnabledChannels: []string{ChannelEmail},
		Email:           EmailConfig{Enabled: false},
	}
	notifier, err := BuildChannelNotifier(db, cfg)
	require.Error(t, err, "a config whose channel cannot be built must fail")
	assert.Nil(t, notifier)
}

// TestBuildChannelNotifier_WritesTheConfiguredChannels pins that the
// notifier writes a row for every channel the config names, and only
// for those.
//
// The channel list is the contract between the writer and the server's
// worker: a row written for a channel the server does not have is
// marked dead and never delivered.
func TestBuildChannelNotifier_WritesTheConfiguredChannels(t *testing.T) {
	db, cleanup := setupNotifyDB(t)
	defer cleanup()
	ctx := context.Background()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	notifier, err := BuildChannelNotifier(db, Config{
		BaseURL:         "http://localhost:8080",
		EnabledChannels: []string{ChannelLog},
		Outbox: OutboxConfig{
			PollInterval: time.Minute,
			MaxAttempts:  3,
			BackoffBase:  time.Second,
		},
	})
	require.NoError(t, err)

	notifier.WFHStateChanged(ctx, WFHEvent{
		RequestID:  "req-1",
		MemberID:   memberID,
		MemberName: "Alice",
		Date:       "2026-12-21",
		OldStatus:  database.WFHStatusPending,
		NewStatus:  database.WFHStatusApproved,
	})

	ids, err := db.ListOutboxIDs(ctx, 10)
	require.NoError(t, err)
	require.Len(t, ids, 1, "one row per (event, recipient, channel)")
	row, err := db.GetOutboxEntry(ctx, ids[0])
	require.NoError(t, err)
	assert.Equal(t, ChannelLog, row.Channel)
}
