package notify

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// blockMarkSent installs a SQLite trigger that makes the "mark sent"
// update fail, the way a locked database would. The trigger only
// aborts the update that sets status = 'sent', so the "mark failed"
// update (which leaves the status alone) still works.
func blockMarkSent(t *testing.T, db *database.DB) {
	t.Helper()
	_, err := db.ExecContext(context.Background(), `
		CREATE TRIGGER block_mark_sent BEFORE UPDATE ON notification_outbox
		WHEN NEW.status = 'sent'
		BEGIN
			SELECT RAISE(ABORT, 'mark sent is blocked');
		END;`)
	require.NoError(t, err)
}

// TestWorker_SendSucceededButMarkFailed_CountsTheAttempt pins the
// fix for the endless resend: the message went out, but the row
// could not be marked as sent, so the next poll would send it again.
//
// Before the fix the attempt counter was only bumped on the failure
// path, so a row whose mark failed stayed at attempts = 0 and was
// re-sent on every poll, for ever, with no dead-letter ceiling. The
// attempt is now counted, so the backoff and the ceiling apply.
func TestWorker_SendSucceededButMarkFailed_CountsTheAttempt(t *testing.T) {
	db, cleanup := setupNotifyDB(t)
	defer cleanup()
	ctx := context.Background()

	enqueueSampleOutbox(t, db)
	blockMarkSent(t, db)

	ch := &workerFakeChannel{name: "test"}
	worker := NewWorker(db, NewStaticResolver(ch), OutboxConfig{
		PollInterval: time.Second,
		MaxAttempts:  3,
		BackoffBase:  time.Minute,
	}, nil)

	worker.drain(ctx)

	got, err := db.GetOutboxEntry(ctx, mustFirstOutboxID(t, db))
	require.NoError(t, err)
	assert.Equal(t, database.OutboxStatusPending, got.Status,
		"the row cannot be marked sent, so it stays pending")
	assert.Equal(t, 1, got.Attempts,
		"a send that could not be marked must still count as an attempt")
	assert.Contains(t, got.LastError, "mark sent",
		"the reason the row was not marked has to be recorded")
	assert.True(t, got.NextAttemptAt.After(time.Now()),
		"the retry must be scheduled in the future, not immediately")
}

// TestWorker_SendSucceededButMarkFailed_DiesAtTheCeiling pins the
// other half: the counted attempt means the dead-letter ceiling
// applies too. A row that keeps failing to be marked is dead after
// MaxAttempts, so it is not re-sent for ever.
func TestWorker_SendSucceededButMarkFailed_DiesAtTheCeiling(t *testing.T) {
	db, cleanup := setupNotifyDB(t)
	defer cleanup()
	ctx := context.Background()

	enqueueSampleOutbox(t, db)
	blockMarkSent(t, db)

	ch := &workerFakeChannel{name: "test"}
	worker := NewWorker(db, NewStaticResolver(ch), OutboxConfig{
		PollInterval: time.Second,
		MaxAttempts:  1,
		BackoffBase:  time.Minute,
	}, nil)

	worker.drain(ctx)

	got, err := db.GetOutboxEntry(ctx, mustFirstOutboxID(t, db))
	require.NoError(t, err)
	assert.Equal(t, database.OutboxStatusDead, got.Status,
		"the row must be dead once the attempt ceiling is reached")
	assert.Equal(t, 1, got.Attempts)
}

// TestOutboxLease_OutlastsTheWorstCaseDrain pins the lease against
// the worst-case drain of one batch: the rows of a batch are claimed
// together, and the last one is only sent after the others have
// waited for their timeout. A lease shorter than that lets the
// worker re-claim (and re-send) a row it is still sending.
func TestOutboxLease_OutlastsTheWorstCaseDrain(t *testing.T) {
	worstCaseDrain := int(drainBatchSize * maxSendDuration / time.Second)
	assert.Greater(t, outboxLeaseSeconds, worstCaseDrain,
		"the lease (%ds) must outlast the worst-case drain of a batch (%ds)",
		outboxLeaseSeconds, worstCaseDrain)
}
