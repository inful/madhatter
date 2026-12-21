package wfh

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/inful/madhatter/internal/errreport"
)

// Scheduler runs the WFH settlement job on a configurable interval.
type Scheduler struct {
	service  *Service
	interval time.Duration
	stopChan chan struct{}
	wg       sync.WaitGroup
	running  bool
	mu       sync.Mutex
	// ctx is the lifetime of the scheduler's settlement runs. The
	// settlement is a long job (the materialiser, the picker over the
	// whole window, the co-presence backfill), and Stop() has to wait
	// for it: the job writes to the database, and a shutdown that
	// cut it in half left the settlement half-applied. With a
	// cancellable context the wait is bounded by the job itself
	// rather than by the orchestrator's SIGTERM grace period.
	//
	// Set in Start, cancelled in Stop.
	//
	// The context lives here on purpose: it is the scheduler's own
	// lifetime, not a request's, and it is cancelled exactly once,
	// by Stop.
	//nolint:containedctx // G107: the scheduler's own lifetime, cancelled by Stop
	ctx    context.Context
	cancel context.CancelFunc
	// ticks counts the number of times runSettle has completed, for
	// tests that need to distinguish the immediate tick from a periodic
	// one. Bumped in runSettle's defer so both success and error paths
	// are counted. Safe to read concurrently via atomic.Int64.
	ticks atomic.Int64
}

// NewScheduler creates a new WFH scheduler. The tick interval comes
// from the service config (WFH_SETTLEMENT_INTERVAL env var, default
// 15 minutes). The old constant of 24h was too coarse for an
// interactive UI — a 15-minute tick keeps the perceived settlement
// latency under the typical request workflow.
func NewScheduler(service *Service) *Scheduler {
	interval := defaultSettlementInterval
	if service != nil && service.Config().SettlementInterval > 0 {
		interval = service.Config().SettlementInterval
	}
	return &Scheduler{
		service:  service,
		interval: interval,
		stopChan: make(chan struct{}),
	}
}

// Start begins the background settlement scheduler.
// Settlement is also run immediately on start.
func (s *Scheduler) Start() error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return errors.New("WFH scheduler is already running")
	}
	s.stopChan = make(chan struct{})
	s.running = true
	s.mu.Unlock()

	slog.Info("starting WFH settlement scheduler")

	// The settlement runs under the scheduler's own context, so Stop()
	// can cancel it instead of waiting for a job that cannot be
	// interrupted.
	s.ctx, s.cancel = context.WithCancel(context.Background())

	// Run once immediately.
	//
	// A panic in the worker takes the process down. It is reported
	// first, so the tracker sees the crash the orchestrator restarts
	// the container for. The immediate tick needs the guard too: it
	// runs on every server start, before the HTTP listener is up, so
	// a panic there kills the process with nothing in the log and
	// nothing in the tracker.
	s.wg.Go(func() {
		defer errreport.ReportPanic(s.ctx)
		s.runSettle(s.ctx)
	})

	// Run periodically.
	s.wg.Go(func() {
		s.periodicSettle()
	})

	return nil
}

// Stop gracefully stops the scheduler.
func (s *Scheduler) Stop() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	s.running = false
	cancel := s.cancel
	s.mu.Unlock()

	slog.Info("stopping WFH settlement scheduler")
	close(s.stopChan)
	// Cancel the settlement before waiting for it: the job writes to
	// the database, and waiting for a job that cannot be interrupted
	// holds the shutdown open for the length of a whole settlement.
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
}

func (s *Scheduler) runSettle(ctx context.Context) {
	defer s.ticks.Add(1)
	if err := s.service.SettlePendingRequests(ctx); err != nil {
		slog.Error("WFH settlement error", "error", err)
		errreport.Capture(ctx, fmt.Errorf("WFH settlement: %w", err))
	}
	// Purge runs after settle so a fresh deploy self-heals into the
	// current+previous retention policy on the first tick. Purge
	// failures are logged, never fatal — a broken purge must not block
	// settlement, and the next tick will retry.
	if s.service.IsPurgeEnabled() {
		if _, _, err := s.service.PurgePastPeriods(ctx); err != nil {
			slog.Error("WFH past-period purge error", "error", err)
			errreport.Capture(ctx, fmt.Errorf("WFH purge: %w", err))
		}
	}
}

func (s *Scheduler) periodicSettle() {
	// A panic in the worker takes the process down. It is reported
	// first, so the tracker sees the crash the orchestrator restarts
	// the container for.
	defer errreport.ReportPanic(s.ctx)

	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			s.runSettle(s.ctx)
		case <-s.stopChan:
			return
		case <-s.ctx.Done():
			return
		}
	}
}
