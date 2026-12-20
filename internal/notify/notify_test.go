package notify

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	logchannel "github.com/inful/madhatter/internal/notify/channels/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeResolver is a minimal RecipientResolver for tests.
type fakeResolver struct {
	byID       map[string]fakeRecipient
	disabled   map[string]bool
	enabledErr error
}

type fakeRecipient struct {
	email string
	name  string
}

func (f fakeResolver) ResolveByID(_ context.Context, memberID string) (string, string, error) {
	r, ok := f.byID[memberID]
	if !ok {
		return "", "", fmt.Errorf("not found: %s", memberID)
	}
	return r.email, r.name, nil
}

// EmailEnabled implements notify.RecipientResolver. The disabled
// map lets tests opt specific members out. A non-nil enabledErr
// simulates a transient DB failure.
func (f fakeResolver) EmailEnabled(_ context.Context, memberID string) (bool, error) {
	if f.enabledErr != nil {
		return true, f.enabledErr
	}
	return !f.disabled[memberID], nil
}

// ListActiveAdmins implements notify.RecipientResolver. The fake
// returns an empty list; tests that need admin fan-out wire a
// custom resolver.
func (f fakeResolver) ListActiveAdmins(_ context.Context) ([]AdminRef, error) {
	return nil, nil
}

// newTestChannelNotifier builds the production ChannelNotifier on top
// of a temp database, with the log channel as the delivery channel.
// The notifier writes the outbox rows; the worker hands them to the
// channel. enabled names the channels that get a row.
func newTestChannelNotifier(t *testing.T, resolver RecipientResolver, enabled []string) (*ChannelNotifier, *database.DB) {
	t.Helper()
	db, cleanup := setupNotifyDB(t)
	t.Cleanup(cleanup)

	r, err := NewRenderer("http://localhost:8080", nil)
	require.NoError(t, err)
	worker := NewWorker(db, NewStaticResolver(logchannel.New(nil)), OutboxConfig{
		PollInterval: time.Second,
		MaxAttempts:  3,
		BackoffBase:  time.Second,
	}, nil)
	return NewChannelNotifier(db, resolver, r, worker, enabled, nil), db
}

// outboxRows returns the outbox rows the notifier wrote.
func outboxRows(t *testing.T, db *database.DB) []database.OutboxEntry {
	t.Helper()
	rows, err := db.ClaimDueOutboxEntries(context.Background(), 10, 60)
	require.NoError(t, err)
	return rows
}

func TestChannelNotifier_SwapRequested_NotifiesTargetOnly(t *testing.T) {
	resolver := fakeResolver{byID: map[string]fakeRecipient{
		"req": {email: "req@example.com", name: "Requester"},
		"tgt": {email: "tgt@example.com", name: "Target"},
	}}
	n, db := newTestChannelNotifier(t, resolver, []string{ChannelLog})

	n.SwapRequested(context.Background(), SwapEvent{
		SwapID:            "swap-1",
		RequesterMemberID: "req",
		RequesterName:     "Requester",
		TargetMemberID:    "tgt",
		TargetName:        "Target",
		RequesterDate:     "2026-07-01",
		TargetDate:        "2026-07-15",
	})

	rows := outboxRows(t, db)
	require.Len(t, rows, 1)
	got := rows[0]
	assert.Equal(t, "tgt@example.com", got.Recipient)
	assert.Equal(t, "Target", got.RecipientName)
	assert.Equal(t, EventSwapRequested, got.EventKind)
	assert.Contains(t, got.Subject, "Requester")
	assert.Contains(t, got.Body, "Target")
	assert.Contains(t, got.Body, "Requester")
	assert.Contains(t, got.Body, "2026-07-01")
	assert.Contains(t, got.Body, "2026-07-15")
}

func TestChannelNotifier_SwapAccepted_NotifiesBothParties(t *testing.T) {
	resolver := fakeResolver{byID: map[string]fakeRecipient{
		"req": {email: "req@example.com", name: "Requester"},
		"tgt": {email: "tgt@example.com", name: "Target"},
	}}
	n, db := newTestChannelNotifier(t, resolver, []string{ChannelLog})

	n.SwapAccepted(context.Background(), SwapEvent{
		SwapID:            "swap-1",
		RequesterMemberID: "req",
		RequesterName:     "Requester",
		TargetMemberID:    "tgt",
		TargetName:        "Target",
		RequesterDate:     "2026-07-01",
		TargetDate:        "2026-07-15",
	})

	rows := outboxRows(t, db)
	require.Len(t, rows, 2)
	recipients := []string{rows[0].Recipient, rows[1].Recipient}
	assert.ElementsMatch(t, []string{"req@example.com", "tgt@example.com"}, recipients)
}

func TestChannelNotifier_NoEnabledChannel_WritesNoRows(t *testing.T) {
	resolver := fakeResolver{byID: map[string]fakeRecipient{
		"tgt": {email: "tgt@example.com", name: "Target"},
	}}
	n, db := newTestChannelNotifier(t, resolver, nil)

	n.SwapRequested(context.Background(), SwapEvent{
		SwapID:         "swap-1",
		TargetMemberID: "tgt",
		TargetName:     "Target",
		RequesterDate:  "2026-07-01",
		TargetDate:     "2026-07-15",
	})

	assert.Empty(t, outboxRows(t, db),
		"with no channel enabled there is nothing to deliver, so no row is written")
}

func TestChannelNotifier_WFHStateChanged_NotifiesRequester(t *testing.T) {
	resolver := fakeResolver{byID: map[string]fakeRecipient{
		"req": {email: "req@example.com", name: "Requester"},
	}}
	n, db := newTestChannelNotifier(t, resolver, []string{ChannelLog})

	n.WFHStateChanged(context.Background(), WFHEvent{
		RequestID:  "wfh-1",
		MemberID:   "req",
		MemberName: "Requester",
		Date:       "2026-08-01",
		OldStatus:  "pending",
		NewStatus:  "approved",
		ActorName:  "system",
	})

	rows := outboxRows(t, db)
	require.Len(t, rows, 1)
	assert.Equal(t, "req@example.com", rows[0].Recipient)
	assert.Contains(t, rows[0].Subject, "approved")
	assert.Contains(t, rows[0].Body, "2026-08-01")
}

func TestChannelNotifier_CoverAssigned_NotifiesCoverMember(t *testing.T) {
	resolver := fakeResolver{byID: map[string]fakeRecipient{
		"cover": {email: "cover@example.com", name: "Cover"},
	}}
	n, db := newTestChannelNotifier(t, resolver, []string{ChannelLog})

	n.CoverAssigned(context.Background(), CoverEvent{
		LeaveID:         "leave-1",
		LeaveMemberID:   "alice",
		LeaveMemberName: "Alice",
		CoverMemberID:   "cover",
		CoverMemberName: "Cover",
		StartDate:       "2026-09-01",
		EndDate:         "2026-09-05",
	})

	rows := outboxRows(t, db)
	require.Len(t, rows, 1)
	assert.Equal(t, "cover@example.com", rows[0].Recipient)
	assert.Contains(t, rows[0].Subject, "Alice")
	assert.Contains(t, rows[0].Body, "2026-09-01")
	assert.Contains(t, rows[0].Body, "2026-09-05")
}

// TestChannelNotifier_PreferenceLookupError_DefaultsEnabled verifies
// the safety net: a transient DB failure during EmailEnabled
// must not silently drop notifications. The notifier logs and
// continues with the message.
func TestChannelNotifier_PreferenceLookupError_DefaultsEnabled(t *testing.T) {
	resolver := fakeResolver{
		byID: map[string]fakeRecipient{
			"tgt": {email: "tgt@example.com", name: "Target"},
		},
		enabledErr: errors.New("simulated DB blip"),
	}
	n, db := newTestChannelNotifier(t, resolver, []string{ChannelLog})

	n.SwapRequested(context.Background(), SwapEvent{
		SwapID:         "swap-1",
		TargetMemberID: "tgt",
		TargetName:     "Target",
		RequesterName:  "Requester",
		RequesterDate:  "2026-09-01",
		TargetDate:     "2026-09-15",
	})

	rows := outboxRows(t, db)
	assert.Len(t, rows, 1,
		"a transient preference error must default to enabled, not drop the message")
}
