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

// TestWorker_DeliveredButNotMarked_IsNeverSentAgain pins the fix for
// the seven-times resend: the message went out, but the row could not
// be marked as sent.
//
// Before the fix the row was rescheduled as pending, so the next poll
// sent the same mail again — seven times over half an hour, with the
// 30s base backoff — and the row was then dead-lettered for a message
// that had been delivered. A successful send is final now: the worker
// remembers the delivered row and retries only the bookkeeping.
func TestWorker_DeliveredButNotMarked_IsNeverSentAgain(t *testing.T) {
	db, cleanup := setupNotifyDB(t)
	defer cleanup()
	ctx := context.Background()

	enqueueSampleOutbox(t, db)
	blockMarkSent(t, db)

	ch := &workerFakeChannel{name: "test"}
	worker := NewWorker(db, NewStaticResolver(ch), OutboxConfig{
		PollInterval: time.Second,
		MaxAttempts:  3,
		BackoffBase:  time.Millisecond,
	}, nil)

	worker.drain(ctx)
	require.Equal(t, 1, ch.Calls())

	// The row is still pending (the mark was blocked), so it comes
	// back around. Make it due again and drain once more.
	id := mustFirstOutboxID(t, db)
	require.NoError(t, db.MarkOutboxFailed(ctx, id, "", time.Now().Add(-time.Minute)))

	worker.drain(ctx)
	assert.Equal(t, 1, ch.Calls(), "a delivered message must never be sent again")

	got, err := db.GetOutboxEntry(ctx, id)
	require.NoError(t, err)
	assert.NotEqual(t, database.OutboxStatusDead, got.Status,
		"a delivered message must not be dead-lettered")
}

// TestWorker_DeliveredButNotMarked_TheMarkIsRetried pins the other
// half: the bookkeeping is retried in-process, so the row is marked as
// sent as soon as the database lets the update through — without the
// message going out a second time.
func TestWorker_DeliveredButNotMarked_TheMarkIsRetried(t *testing.T) {
	db, cleanup := setupNotifyDB(t)
	defer cleanup()
	ctx := context.Background()

	enqueueSampleOutbox(t, db)
	blockMarkSent(t, db)

	ch := &workerFakeChannel{name: "test"}
	worker := NewWorker(db, NewStaticResolver(ch), OutboxConfig{
		PollInterval: time.Second,
		MaxAttempts:  3,
		BackoffBase:  time.Millisecond,
	}, nil)

	worker.drain(ctx)
	require.Equal(t, 1, ch.Calls())
	id := mustFirstOutboxID(t, db)

	// The database recovers: the trigger that blocked the update is
	// dropped.
	_, err := db.ExecContext(ctx, "DROP TRIGGER block_mark_sent")
	require.NoError(t, err)

	worker.drain(ctx)

	got, err := db.GetOutboxEntry(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, database.OutboxStatusSent, got.Status,
		"the bookkeeping must be retried without sending the message again")
	assert.Equal(t, 1, ch.Calls(), "the message must not go out again")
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

// TestOutboxLease_DoesNotHoldRowsBack pins the other half: the lease
// must not be longer than the drain it protects.
//
// The claim hides the whole batch, and a deploy that cancels the
// drain mid-batch delays every unsent row by the length of the
// lease. With the old 32-row batch the lease was 33 minutes, so
// every deploy silently held the notifications back for half an
// hour — for a team that gets a handful of notifications a day.
func TestOutboxLease_DoesNotHoldRowsBack(t *testing.T) {
	assert.LessOrEqual(t, outboxLeaseSeconds, 600,
		"the lease (%ds) must not hold the notifications back for half an hour",
		outboxLeaseSeconds)
}
