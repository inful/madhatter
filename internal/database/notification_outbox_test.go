package database

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNotificationOutbox_EnqueueAndGet(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	id, err := db.EnqueueOutboxEntry(
		ctx,
		"test.event",
		OutboxChannelEmail,
		"alice@example.com",
		"Alice",
		"Test subject",
		"Test body",
		"", // no unsubscribe URL
	)
	require.NoError(t, err)
	require.NotEmpty(t, id)

	got, err := db.GetOutboxEntry(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, id, got.ID)
	assert.Equal(t, "test.event", got.EventKind)
	assert.Equal(t, OutboxChannelEmail, got.Channel)
	assert.Equal(t, "alice@example.com", got.Recipient)
	assert.Equal(t, "Alice", got.RecipientName)
	assert.Equal(t, "Test subject", got.Subject)
	assert.Equal(t, "Test body", got.Body)
	assert.Equal(t, 0, got.Attempts)
	assert.Equal(t, OutboxStatusPending, got.Status)
	assert.Nil(t, got.SentAt)
}

func TestNotificationOutbox_EnqueueEmptyRecipientName_StoredAsEmpty(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	id, err := db.EnqueueOutboxEntry(
		ctx,
		"test.event",
		OutboxChannelEmail,
		"alice@example.com",
		"", // no display name
		"Subject",
		"Body",
		"", // no unsubscribe URL
	)
	require.NoError(t, err)

	got, err := db.GetOutboxEntry(ctx, id)
	require.NoError(t, err)
	assert.Empty(t, got.RecipientName)
	assert.Empty(t, got.UnsubscribeURL)
}

// TestNotificationOutbox_UnsubscribeURL_Roundtrip verifies that
// the per-row unsubscribe URL survives the enqueue/claim roundtrip.
// The email channel uses it to stamp the List-Unsubscribe header.
func TestNotificationOutbox_UnsubscribeURL_Roundtrip(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	const url = "https://rota.example.com/unsubscribe?token=alice-id"
	id, err := db.EnqueueOutboxEntry(ctx,
		"e", OutboxChannelEmail, "alice@example.com", "Alice", "s", "b", url)
	require.NoError(t, err)

	got, err := db.GetOutboxEntry(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, url, got.UnsubscribeURL)

	// The URL must also survive the claim path.
	claimed, err := db.ClaimDueOutboxEntries(ctx, 10, 60)
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	assert.Equal(t, url, claimed[0].UnsubscribeURL)
}

func TestNotificationOutbox_ClaimDue_OnlyReturnsDueRows(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	// One row that's due now.
	dueID, err := db.EnqueueOutboxEntry(ctx, "e", OutboxChannelEmail, "a@x", "A", "s", "b", "")
	require.NoError(t, err)

	// One row whose next_attempt_at is in the future (manually pushed).
	futureID, err := db.EnqueueOutboxEntry(ctx, "e", OutboxChannelEmail, "b@x", "B", "s", "b", "")
	require.NoError(t, err)
	future := time.Now().Add(time.Hour)
	require.NoError(t, db.MarkOutboxFailed(ctx, futureID, "transient", future))

	claimed, err := db.ClaimDueOutboxEntries(ctx, 10, 60)
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	assert.Equal(t, dueID, claimed[0].ID)
}

func TestNotificationOutbox_ClaimDue_RespectsLimit(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	for range 5 {
		_, err := db.EnqueueOutboxEntry(ctx, "e", OutboxChannelEmail, "a@x", "A", "s", "b", "")
		require.NoError(t, err)
	}

	claimed, err := db.ClaimDueOutboxEntries(ctx, 2, 60)
	require.NoError(t, err)
	assert.Len(t, claimed, 2)
}

func TestNotificationOutbox_MarkSent_TransitionsToSent(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	id, err := db.EnqueueOutboxEntry(ctx, "e", OutboxChannelEmail, "a@x", "A", "s", "b", "")
	require.NoError(t, err)

	require.NoError(t, db.MarkOutboxSent(ctx, id))

	got, err := db.GetOutboxEntry(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, OutboxStatusSent, got.Status)
	assert.NotNil(t, got.SentAt)
	assert.Empty(t, got.LastError)
}

func TestNotificationOutbox_MarkFailed_IncrementsAttemptsAndSchedulesRetry(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	id, err := db.EnqueueOutboxEntry(ctx, "e", OutboxChannelEmail, "a@x", "A", "s", "b", "")
	require.NoError(t, err)

	next := time.Now().Add(5 * time.Minute)
	require.NoError(t, db.MarkOutboxFailed(ctx, id, "smtp timeout", next))

	got, err := db.GetOutboxEntry(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, OutboxStatusPending, got.Status, "should stay pending after a transient failure")
	assert.Equal(t, 1, got.Attempts)
	assert.Equal(t, "smtp timeout", got.LastError)
	assert.WithinDuration(t, next, got.NextAttemptAt, time.Second)
}

func TestNotificationOutbox_MarkDead_TransitionsToDead(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	id, err := db.EnqueueOutboxEntry(ctx, "e", OutboxChannelEmail, "a@x", "A", "s", "b", "")
	require.NoError(t, err)

	now := time.Now()
	require.NoError(t, db.MarkOutboxDead(ctx, id, "max attempts exceeded", now))

	got, err := db.GetOutboxEntry(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, OutboxStatusDead, got.Status)
	assert.Equal(t, 1, got.Attempts)
	assert.Equal(t, "max attempts exceeded", got.LastError)
}

func TestNotificationOutbox_FailedRowsAreDueAfterNextAttempt(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	id, err := db.EnqueueOutboxEntry(ctx, "e", OutboxChannelEmail, "a@x", "A", "s", "b", "")
	require.NoError(t, err)

	// Schedule a retry in the past; the row should be picked up.
	past := time.Now().Add(-time.Minute)
	require.NoError(t, db.MarkOutboxFailed(ctx, id, "transient", past))

	claimed, err := db.ClaimDueOutboxEntries(ctx, 10, 60)
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	assert.Equal(t, id, claimed[0].ID)
	assert.Equal(t, 1, claimed[0].Attempts)
}

func TestNotificationOutbox_DeadRowsAreNotClaimed(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	id, err := db.EnqueueOutboxEntry(ctx, "e", OutboxChannelEmail, "a@x", "A", "s", "b", "")
	require.NoError(t, err)
	require.NoError(t, db.MarkOutboxDead(ctx, id, "gave up", time.Now()))

	claimed, err := db.ClaimDueOutboxEntries(ctx, 10, 60)
	require.NoError(t, err)
	assert.Empty(t, claimed)
}

func TestNotificationOutbox_Constants(t *testing.T) {
	// Sanity check the exposed constants so a typo doesn't silently
	// break config validation.
	assert.Equal(t, "email", OutboxChannelEmail)
	assert.Equal(t, "pending", OutboxStatusPending)
	assert.Equal(t, "sent", OutboxStatusSent)
	assert.Equal(t, "dead", OutboxStatusDead)
}

// TestNotificationOutbox_ClaimDue_LeasesTheClaimedRow pins the claim
// contract: a claimed row is not handed out again while it is in
// flight.
//
// The claim used to be a plain SELECT, so the next poll of the same
// worker picked the same row up again while the first send was still
// running — a send slower than the poll interval was delivered twice,
// and a restart between the SMTP accept and the "sent" mark re-sent
// the message.
func TestNotificationOutbox_ClaimDue_LeasesTheClaimedRow(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	id, err := db.EnqueueOutboxEntry(ctx, "e", OutboxChannelEmail, "a@x", "A", "s", "b", "")
	require.NoError(t, err)

	first, err := db.ClaimDueOutboxEntries(ctx, 10, 300)
	require.NoError(t, err)
	require.Len(t, first, 1)
	require.Equal(t, id, first[0].ID)

	second, err := db.ClaimDueOutboxEntries(ctx, 10, 300)
	require.NoError(t, err)
	require.Empty(t, second, "a claimed row must not be handed out again")

	// The lease expires: the row becomes due again, so a send that
	// never completed is retried rather than lost.
	_, err = db.ExecContext(ctx,
		"UPDATE notification_outbox SET next_attempt_at = datetime('now', '-1 minute') WHERE id = ?", id)
	require.NoError(t, err)

	third, err := db.ClaimDueOutboxEntries(ctx, 10, 300)
	require.NoError(t, err)
	require.Len(t, third, 1, "the row must come back when the lease expires")
	require.Equal(t, id, third[0].ID)
}

// TestPurgeSentOutboxEntries_DeletesOldDeliveredAndDeadRows pins the
// retention contract: delivered and dead rows created before the
// cutoff go, and nothing else does.
//
// The outbox kept every row forever — recipient, name, rendered body
// and unsubscribe URL — so the table grew without bound and the
// personal data in it was never released. The purge used to delete
// only status='sent' rows, so a row that exhausted its attempts —
// dead — survived every purge. That is exactly when the table grows
// fastest: an SMTP outage for 40 minutes turns every queued
// notification dead, and those rows then kept the recipients' details
// and their live unsubscribe URLs for ever.
//
// A pending row is the queue, and a recent row is still inside the
// retention window, so both stay.
func TestPurgeSentOutboxEntries_DeletesOldDeliveredAndDeadRows(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	oldSent, err := db.EnqueueOutboxEntry(ctx, "e", OutboxChannelEmail, "old@example.com", "Old", "s", "b", "")
	require.NoError(t, err)
	require.NoError(t, db.MarkOutboxSent(ctx, oldSent))

	newSent, err := db.EnqueueOutboxEntry(ctx, "e", OutboxChannelEmail, "new@example.com", "New", "s", "b", "")
	require.NoError(t, err)
	require.NoError(t, db.MarkOutboxSent(ctx, newSent))

	pending, err := db.EnqueueOutboxEntry(ctx, "e", OutboxChannelEmail, "pending@example.com", "Pending", "s", "b", "")
	require.NoError(t, err)

	oldDead, err := db.EnqueueOutboxEntry(ctx, "e", OutboxChannelEmail, "dead@example.com", "Dead", "s", "b", "")
	require.NoError(t, err)
	require.NoError(t, db.MarkOutboxDead(ctx, oldDead, "relay down", time.Now()))

	newDead, err := db.EnqueueOutboxEntry(ctx, "e", OutboxChannelEmail, "newdead@example.com", "NewDead", "s", "b", "")
	require.NoError(t, err)
	require.NoError(t, db.MarkOutboxDead(ctx, newDead, "relay down", time.Now()))

	// Backdate the two old rows so they fall outside the window.
	for _, id := range []string{oldSent, oldDead} {
		_, err = db.ExecContext(ctx,
			"UPDATE notification_outbox SET created_at = datetime('now', '-40 days') WHERE id = ?", id)
		require.NoError(t, err)
	}

	deleted, err := db.PurgeSentOutboxEntries(ctx, time.Now().UTC().Add(-30*24*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, int64(2), deleted, "the old delivered and the old dead row must be deleted")

	_, err = db.GetOutboxEntry(ctx, oldSent)
	require.Error(t, err, "the old delivered row must be gone")
	_, err = db.GetOutboxEntry(ctx, oldDead)
	require.Error(t, err, "the old dead row must be gone too")
	_, err = db.GetOutboxEntry(ctx, newSent)
	require.NoError(t, err, "a recent delivered row must survive")
	_, err = db.GetOutboxEntry(ctx, newDead)
	require.NoError(t, err, "a recent dead row must survive")
	_, err = db.GetOutboxEntry(ctx, pending)
	require.NoError(t, err, "a pending row must survive")
}
