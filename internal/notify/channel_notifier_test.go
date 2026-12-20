package notify

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/notify/channels"
)

// recordingChannel is a channels.Channel that records every Send call.
type recordingChannel struct {
	mu    sync.Mutex
	sent  []channels.OutboundMessage
	failN int // first failN calls return err
	calls int
}

func (c *recordingChannel) Name() string { return "test" }
func (c *recordingChannel) Send(_ context.Context, msg channels.OutboundMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.calls <= c.failN {
		return assert.AnError
	}
	c.sent = append(c.sent, msg)
	return nil
}

func (c *recordingChannel) Sent() []channels.OutboundMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]channels.OutboundMessage, len(c.sent))
	copy(out, c.sent)
	return out
}

type stubResolver struct {
	byID     map[string]fakeRecipient
	disabled map[string]bool
}

func (s stubResolver) ResolveByID(_ context.Context, id string) (string, string, error) {
	r, ok := s.byID[id]
	if !ok {
		return "", "", errUnknownMember
	}
	return r.email, r.name, nil
}

// EmailEnabled implements notify.RecipientResolver. By default
// every member is enabled; tests opt specific members out via
// the disabled map.
func (s stubResolver) EmailEnabled(_ context.Context, id string) (bool, error) {
	return !s.disabled[id], nil
}

// ListActiveAdmins implements notify.RecipientResolver. The stub
// returns an empty list; tests that need admin fan-out wire a
// custom resolver.
func (s stubResolver) ListActiveAdmins(_ context.Context) ([]AdminRef, error) {
	return nil, nil
}

var errUnknownMember = stringError("unknown")

type stringError string

func (e stringError) Error() string { return string(e) }

func TestChannelNotifier_EnqueuesOneRowPerRecipientPerChannel(t *testing.T) {
	db, cleanup := setupNotifyDB(t)
	defer cleanup()
	ctx := context.Background()

	resolver := stubResolver{byID: map[string]fakeRecipient{
		"tgt": {email: "tgt@example.com", name: "Target"},
	}}
	r, err := newRenderer("https://x", nil)
	require.NoError(t, err)

	ch := &recordingChannel{}
	worker := NewWorker(db, NewStaticResolver(ch), OutboxConfig{
		PollInterval: time.Hour, MaxAttempts: 5, BackoffBase: time.Second,
	}, nil)
	n := NewChannelNotifier(db, resolver, r, worker, []string{"test"}, nil)

	n.SwapRequested(ctx, SwapEvent{
		RequesterMemberID: "req",
		RequesterName:     "Requester",
		TargetMemberID:    "tgt",
		TargetName:        "Target",
		RequesterDate:     "2026-07-01",
		TargetDate:        "2026-07-15",
	})

	rows, err := db.ClaimDueOutboxEntries(ctx, 10, 60)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, EventSwapRequested, rows[0].EventKind)
	assert.Equal(t, "tgt@example.com", rows[0].Recipient)
	assert.Equal(t, "test", rows[0].Channel)
	assert.Contains(t, rows[0].Subject, "Requester")
	assert.Contains(t, rows[0].Body, "Target")
}

// TestChannelNotifier_UnsubscribeURL_OnlyForTheEmailChannel pins
// where the one-click unsubscribe URL is stored.
//
// The URL carries a live HMAC token. The email channel needs it (it
// stamps the List-Unsubscribe header at send time), but no other
// channel may carry it: an outbox row is a thing that gets logged,
// exported and read by operators.
func TestChannelNotifier_UnsubscribeURL_OnlyForTheEmailChannel(t *testing.T) {
	db, cleanup := setupNotifyDB(t)
	defer cleanup()
	ctx := context.Background()

	resolver := stubResolver{byID: map[string]fakeRecipient{
		"tgt": {email: "tgt@example.com", name: "Target"},
	}}
	r, err := NewRenderer("https://rota.example.com",
		UnsubscribeURLFactory("https://rota.example.com", "test-secret"))
	require.NoError(t, err)

	ch := &recordingChannel{}
	worker := NewWorker(db, NewStaticResolver(ch), OutboxConfig{
		PollInterval: time.Hour, MaxAttempts: 5, BackoffBase: time.Second,
	}, nil)
	n := NewChannelNotifier(db, resolver, r, worker, []string{ChannelEmail, ChannelLog}, nil)

	n.SwapRequested(ctx, SwapEvent{
		TargetMemberID: "tgt",
		TargetName:     "Target",
		RequesterDate:  "2026-07-01",
		TargetDate:     "2026-07-15",
	})

	rows, err := db.ClaimDueOutboxEntries(ctx, 10, 60)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, row := range rows {
		switch row.Channel {
		case ChannelEmail:
			assert.NotEmpty(t, row.UnsubscribeURL,
				"the email channel needs the URL for the List-Unsubscribe header")
		case ChannelLog:
			assert.Empty(t, row.UnsubscribeURL,
				"a non-email row must not carry the token")
		}
	}
}

func TestChannelNotifier_UnknownRecipient_Skipped(t *testing.T) {
	db, cleanup := setupNotifyDB(t)
	defer cleanup()
	ctx := context.Background()

	resolver := stubResolver{byID: map[string]fakeRecipient{}}
	r, err := newRenderer("https://x", nil)
	require.NoError(t, err)

	ch := &recordingChannel{}
	worker := NewWorker(db, NewStaticResolver(ch), OutboxConfig{
		PollInterval: time.Hour, MaxAttempts: 5, BackoffBase: time.Second,
	}, nil)
	n := NewChannelNotifier(db, resolver, r, worker, []string{"test"}, nil)

	// Should not panic, should not enqueue anything.
	n.SwapRequested(ctx, SwapEvent{
		RequesterMemberID: "req",
		TargetMemberID:    "missing",
		RequesterDate:     "2026-07-01",
		TargetDate:        "2026-07-15",
	})

	rows, err := db.ClaimDueOutboxEntries(ctx, 10, 60)
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestChannelNotifier_StartStopIsIdempotent(t *testing.T) {
	db, cleanup := setupNotifyDB(t)
	defer cleanup()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	r, err := newRenderer("https://x", nil)
	require.NoError(t, err)
	ch := &recordingChannel{}
	worker := NewWorker(db, NewStaticResolver(ch), OutboxConfig{
		PollInterval: time.Hour, MaxAttempts: 5, BackoffBase: time.Second,
	}, nil)
	n := NewChannelNotifier(db, stubResolver{}, r, worker, []string{"test"}, nil)
	n.Start(ctx)
	n.Start(ctx) // no-op
	cancel()
	n.Stop()
	n.Stop() // no-op
}

// TestChannelNotifier_DisabledRecipient_NotEnqueued verifies the
// end-to-end unsubscribe path through the outbox: when
// EmailEnabled returns false, no outbox row is written and the
// recipient's email never reaches the worker.
func TestChannelNotifier_DisabledRecipient_NotEnqueued(t *testing.T) {
	db, cleanup := setupNotifyDB(t)
	defer cleanup()
	ctx := t.Context()

	r, err := newRenderer("https://x", nil)
	require.NoError(t, err)
	ch := &recordingChannel{}
	worker := NewWorker(db, NewStaticResolver(ch), OutboxConfig{
		PollInterval: time.Hour, MaxAttempts: 5, BackoffBase: time.Second,
	}, nil)

	resolver := stubResolver{
		byID: map[string]fakeRecipient{
			"tgt": {email: "tgt@example.com", name: "Target"},
		},
		disabled: map[string]bool{"tgt": true},
	}
	n := NewChannelNotifier(db, resolver, r, worker, []string{"test"}, nil)

	n.SwapRequested(ctx, SwapEvent{
		SwapID:         "swap-1",
		TargetMemberID: "tgt",
		TargetName:     "Target",
		RequesterName:  "Requester",
		RequesterDate:  "2026-09-01",
		TargetDate:     "2026-09-15",
	})

	// Drive a single drain via the worker to make sure no row is
	// sitting in the outbox.
	worker.drain(ctx)
	assert.Empty(t, ch.Sent(), "no channel call when recipient has unsubscribed")

	rows, err := db.ClaimDueOutboxEntries(ctx, 10, 60)
	require.NoError(t, err)
	assert.Empty(t, rows, "no outbox row written for an unsubscribed recipient")
}

// TestChannelNotifier_MalformedRecipient_NotEnqueued verifies that
// a recipient whose email doesn't parse as a single RFC 5322
// address is dropped at enqueue time, not after the worker has
// burned 5 retries on it. This is the defensive fix for the
// data-entry problem where a stray env-var name (e.g.
// "NOTIFY_BASE_URL") ended up in team_members.email.
func TestChannelNotifier_MalformedRecipient_NotEnqueued(t *testing.T) {
	db, cleanup := setupNotifyDB(t)
	defer cleanup()
	ctx := t.Context()

	r, err := newRenderer("https://x", nil)
	require.NoError(t, err)
	ch := &recordingChannel{}
	worker := NewWorker(db, NewStaticResolver(ch), OutboxConfig{
		PollInterval: time.Hour, MaxAttempts: 5, BackoffBase: time.Second,
	}, nil)

	resolver := stubResolver{
		byID: map[string]fakeRecipient{
			"alice": {email: "alice@example.com", name: "Alice"},
			"bad":   {email: "NOTIFY_BASE_URL", name: "Bad"},
			"trail": {email: "trail@example.com NOTIFY_BASE_URL", name: "Trail"},
		},
	}
	n := NewChannelNotifier(db, resolver, r, worker, []string{"test"}, nil)

	n.CoverAssigned(ctx, CoverEvent{
		LeaveID:         "leave-1",
		LeaveMemberID:   "alice",
		LeaveMemberName: "Alice",
		CoverMemberID:   "bad",
		CoverMemberName: "Bad",
		StartDate:       "2026-09-01",
		EndDate:         "2026-09-05",
	})
	n.CoverAssigned(ctx, CoverEvent{
		LeaveID:         "leave-1",
		LeaveMemberID:   "alice",
		LeaveMemberName: "Alice",
		CoverMemberID:   "trail",
		CoverMemberName: "Trail",
		StartDate:       "2026-09-01",
		EndDate:         "2026-09-05",
	})
	// Sanity: a well-formed recipient still goes through.
	n.CoverAssigned(ctx, CoverEvent{
		LeaveID:         "leave-1",
		LeaveMemberID:   "alice",
		LeaveMemberName: "Alice",
		CoverMemberID:   "alice",
		CoverMemberName: "Alice",
		StartDate:       "2026-09-01",
		EndDate:         "2026-09-05",
	})

	worker.drain(ctx)
	require.Len(t, ch.Sent(), 1, "only the well-formed recipient should be sent")
	assert.Equal(t, "alice@example.com", ch.Sent()[0].Recipient)

	rows, err := db.ClaimDueOutboxEntries(ctx, 10, 60)
	require.NoError(t, err)
	assert.Empty(t, rows, "no outbox row written for malformed recipients")
}

// setupNotifyDB creates a temp database for notify tests.
func setupNotifyDB(t *testing.T) (*database.DB, func()) {
	t.Helper()
	dir := t.TempDir()
	db, err := database.New(dir + "/test.db")
	require.NoError(t, err)
	return db, func() { _ = db.Close() }
}
