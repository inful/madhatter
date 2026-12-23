package notify

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/errreport"
	"github.com/inful/madhatter/internal/notify/channels"
)

// MaxBackoff is the upper bound for retry delays. The exponential
// growth from BackoffBase stops here, regardless of attempts.
const MaxBackoff = time.Hour

// drainBatchSize is how many rows the worker claims per tick. It is
// deliberately small: the rows of a batch are claimed together, so
// the lease has to cover the whole batch, and a deploy that cancels
// the drain mid-batch delays every unsent row by the length of the
// lease. A team gets a handful of notifications a day, so four rows
// per tick is plenty.
const drainBatchSize = 4

// maxSendDuration bounds how long one send can take. It mirrors the
// email channel's deadline (channels/email.sendTimeout, 30s), which
// is refreshed once before the data transfer — the slow part — so a
// send can take two of those windows.
const maxSendDuration = 60 * time.Second

// outboxLeaseSeconds is how long a claimed row is hidden from the
// next claim. It must be longer than the worst-case drain of one
// batch: the rows of a batch are claimed together and the last one is
// only sent after the others have waited for their timeout, so a
// shorter lease lets the worker re-claim — and re-send — a row it is
// still sending.
//
// The worst case is drainBatchSize sends of maxSendDuration each
// (4 x 60s = 240s), plus a minute of slack.
const outboxLeaseSeconds = int(drainBatchSize*maxSendDuration/time.Second) + 60

// channelResolver returns the Channel registered under the given name.
// The production resolver is a static map; tests can inject a custom
// resolver that swaps the channel implementation on demand.
type channelResolver interface {
	Resolve(name string) (channels.Channel, bool)
}

// staticChannelResolver is a fixed map of channels keyed by name.
type staticChannelResolver struct {
	channels map[string]channels.Channel
}

func (r staticChannelResolver) Resolve(name string) (channels.Channel, bool) {
	ch, ok := r.channels[name]
	return ch, ok
}

// Worker drains the notification_outbox table. The producer side
// (ChannelNotifier) writes the rows; the worker claims the due ones
// and dispatches them to the registered channel.
type Worker struct {
	db       *database.DB
	resolver channelResolver
	cfg      OutboxConfig
	logger   *slog.Logger

	// mu guards unmarked, the rows whose message went out but whose
	// bookkeeping could not be written.
	mu sync.Mutex
	// unmarked holds the ids of the delivered rows that are still not
	// marked as sent. A delivered message is never sent again: only
	// the mark is retried.
	unmarked map[string]bool
}

// maxUnmarkedEntries bounds the set of delivered-but-unmarked rows.
//
// The set is a safety net, not a ledger: an id in it is what stops a
// message from being sent a second time. A forgotten id costs one
// duplicate mail; a set that grows for ever costs the process its
// memory, and the database that refuses the mark is exactly the
// database that leaves the rows in it. The set is emptied when it
// grows past the bound: the messages it remembered may be sent once
// more, which is the cheaper of the two.
const maxUnmarkedEntries = 1000

// NewWorker returns a Worker that uses the given DB, channel resolver,
// and outbox configuration. A nil logger falls back to slog.Default().
func NewWorker(db *database.DB, resolver channelResolver, cfg OutboxConfig, logger *slog.Logger) *Worker {
	if logger == nil {
		logger = slog.Default()
	}
	return &Worker{
		db:       db,
		resolver: resolver,
		cfg:      cfg,
		logger:   logger,
		unmarked: make(map[string]bool),
	}
}

// Run blocks until ctx is cancelled, polling the outbox at the
// configured interval and dispatching due rows to the registered
// channel. Each row that fails is rescheduled with exponential
// backoff up to MaxBackoff; rows that hit cfg.MaxAttempts are
// marked dead.
//
// Run is intended to be launched in a goroutine by the server at
// startup. Cancellation via ctx is the only shutdown signal.
func (w *Worker) Run(ctx context.Context) {
	// A panic in the worker takes the process down. It is reported
	// first, so the tracker sees the crash the orchestrator restarts
	// the container for.
	defer errreport.ReportPanic(ctx)

	ticker := time.NewTicker(w.cfg.PollInterval)
	defer ticker.Stop()

	w.logger.Info(
		"notify worker started",
		slog.Duration("poll_interval", w.cfg.PollInterval),
		slog.Int("max_attempts", w.cfg.MaxAttempts),
	)

	for {
		// Drain eagerly on entry, then on every tick. This way a
		// short poll interval still sees traffic quickly without
		// waiting a full interval after Start.
		w.drain(ctx)

		select {
		case <-ctx.Done():
			w.logger.Info("notify worker stopped")
			return
		case <-ticker.C:
		}
	}
}

// drain processes one batch of due outbox rows. It is exposed (rather
// than being a private helper) so tests can drive a single drain
// deterministically without depending on the ticker.
func (w *Worker) drain(ctx context.Context) {
	w.retryUnmarked(ctx)
	rows, err := w.db.ClaimDueOutboxEntries(ctx, drainBatchSize, outboxLeaseSeconds)
	if err != nil {
		w.logger.Warn("notify worker: claim due entries failed",
			slog.String("err", err.Error()))
		return
	}
	for i := range rows {
		// Check cancellation between rows so shutdown is prompt.
		if ctx.Err() != nil {
			return
		}
		w.dispatch(ctx, rows[i])
	}
}

// dispatch handles a single outbox row: look up the channel, call
// Send, and update the row's status/attempts accordingly.
func (w *Worker) dispatch(ctx context.Context, row database.OutboxEntry) {
	// The message already went out on an earlier attempt; only the
	// bookkeeping is left. Sending it again would deliver the same
	// notification twice, and a delivered message must not be
	// dead-lettered either.
	if w.wasDelivered(row.ID) {
		w.markDelivered(ctx, row.ID)
		return
	}

	ch, ok := w.resolver.Resolve(row.Channel)
	if !ok {
		// Unknown channel; mark dead immediately. This shouldn't
		// happen in production because the notifier only writes rows
		// for channels it knows about, but defensive coding costs
		// little.
		_ = w.db.MarkOutboxDead(ctx, row.ID, "unknown channel: "+row.Channel, time.Now())
		w.logger.Warn(
			"notify worker: unknown channel",
			slog.String("id", row.ID),
			slog.String("channel", row.Channel),
		)
		return
	}

	msg := channels.OutboundMessage{
		EventKind:      row.EventKind,
		Recipient:      row.Recipient,
		RecipientName:  row.RecipientName,
		Subject:        row.Subject,
		Body:           row.Body,
		UnsubscribeURL: row.UnsubscribeURL,
	}
	err := ch.Send(ctx, msg)
	if err == nil {
		// A successful send is final. The mark is bookkeeping, not
		// delivery: a failure here must never turn into a second
		// send of the same message.
		w.markDelivered(ctx, row.ID)
		return
	}

	// Transient failure: increment attempts and reschedule with
	// exponential backoff. If attempts has hit the max, mark dead.
	w.reschedule(ctx, row, row.Attempts+1, err)
}

// markDelivered writes the bookkeeping for a row whose message went
// out. When the update fails — a locked database is the usual cause —
// the row is remembered as delivered, so only the mark is retried and
// the message is never sent a second time.
func (w *Worker) markDelivered(ctx context.Context, id string) {
	if err := w.db.MarkOutboxSent(ctx, id); err != nil {
		w.rememberUnmarked(id)
		w.logger.Warn("notify worker: delivered but not marked",
			slog.String("id", id),
			slog.String("err", err.Error()))
		return
	}
	w.mu.Lock()
	delete(w.unmarked, id)
	w.mu.Unlock()
}

// rememberUnmarked records a delivered row whose bookkeeping failed,
// so the message is not sent a second time.
//
// The set is emptied when it grows past its bound: the messages it
// remembered may be sent once more, which is the cheaper of the two
// outcomes.
func (w *Worker) rememberUnmarked(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.unmarked) >= maxUnmarkedEntries {
		clear(w.unmarked)
	}
	w.unmarked[id] = true
}

// wasDelivered reports whether the row's message already went out.
func (w *Worker) wasDelivered(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.unmarked[id]
}

// retryUnmarked re-attempts the bookkeeping for the rows that were
// delivered but could not be marked as sent. It runs on every drain,
// so the row is marked as sent as soon as the database lets the
// update through.
func (w *Worker) retryUnmarked(ctx context.Context) {
	w.mu.Lock()
	ids := make([]string, 0, len(w.unmarked))
	for id := range w.unmarked {
		ids = append(ids, id)
	}
	w.mu.Unlock()
	for _, id := range ids {
		w.markDelivered(ctx, id)
	}
}

// reschedule records a failed attempt: the attempt counter grows by
// one, the row is pushed to the backoff window, and a row that hit
// the attempt ceiling is marked dead instead.
//
// It is used when the send failed. A send that worked is never
// rescheduled — see markDelivered.
func (w *Worker) reschedule(ctx context.Context, row database.OutboxEntry, attempts int, err error) {
	reason := err.Error()
	if attempts >= w.cfg.MaxAttempts {
		_ = w.db.MarkOutboxDead(ctx, row.ID, reason, time.Now())
		// A dead row is a notification that will not be delivered —
		// there is no other place it is reported, and the row itself
		// is kept (the purge only removes delivered rows) so the
		// failure is still inspectable.
		w.logger.Error(
			"notify worker: max attempts reached, marking dead",
			slog.String("id", row.ID),
			slog.String("channel", row.Channel),
			slog.Int("attempts", attempts),
			slog.String("err", reason),
		)
		// The dead transition is the event. The intermediate retries
		// are not reported: each of them is retried with a backoff,
		// and reporting every attempt would flood the tracker.
		errreport.Capture(ctx, fmt.Errorf("notification not delivered: %w", err))
		return
	}
	next := w.computeNextAttempt(attempts)
	if markErr := w.db.MarkOutboxFailed(ctx, row.ID, reason, next); markErr != nil {
		w.logger.Warn("notify worker: mark failed",
			slog.String("id", row.ID),
			slog.String("err", markErr.Error()))
	}
	w.logger.Info(
		"notify worker: retry scheduled",
		slog.String("id", row.ID),
		slog.String("channel", row.Channel),
		slog.Int("attempts", attempts),
		slog.Duration("next_in", time.Until(next)),
		slog.String("err", reason),
	)
}

// computeNextAttempt returns the backoff for the (1-indexed) attempt
// number. The formula is base * 2^(attempts-1), capped at MaxBackoff.
func (w *Worker) computeNextAttempt(attempts int) time.Time {
	if attempts < 1 {
		attempts = 1
	}
	const backoffExponentBase = 2
	mult := math.Pow(backoffExponentBase, float64(attempts-1))
	d := time.Duration(float64(w.cfg.BackoffBase) * mult)
	d = min(d, MaxBackoff)
	return time.Now().Add(d)
}
