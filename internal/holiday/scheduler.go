package holiday

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/inful/madhatter/internal/errreport"
)

const (
	dailyInterval = 24 * time.Hour

	// initialFetchTimeout bounds the blocking first fetch in Start.
	// The store has to be populated before startup continues — the
	// working-day counts that drive the rota depend on the holiday
	// set — but an unreachable iCal source must not hold the
	// process hostage: on timeout the fetch is abandoned, the store
	// stays empty and the periodic fetcher takes over.
	initialFetchTimeout = 10 * time.Second

	// manualFetchTimeout bounds a fetch that an operator asked for.
	// It matches the iCal client's own timeout.
	manualFetchTimeout = 30 * time.Second

	// failedFetchRetryDelay is how long the periodic fetcher waits
	// before it tries again after a fetch failed. The first fetch
	// runs during Start; when it fails the store stays empty, and
	// everything that counts working days right after startup (the
	// cover reassignment hook, the first schedule fill) counts them
	// without the holidays. Waiting a full interval would leave the
	// process running with no holidays for a day.
	failedFetchRetryDelay = time.Minute
)

// Scheduler manages the background job for fetching holidays from iCal URLs.
type Scheduler struct {
	store     *Store
	fetcher   holidayFetcher
	urls      []string
	running   bool
	stopChan  chan struct{}
	wg        sync.WaitGroup
	interval  time.Duration
	lastFetch time.Time
	lastError error
	mu        sync.RWMutex
}

// holidayFetcher is the subset of ICalFetcher the scheduler needs. Defined as an interface
// so tests can substitute a stub that avoids HTTP I/O.
type holidayFetcher interface {
	// FetchFeeds reports the outcome per feed URL. A feed that
	// failed keeps the holidays it delivered last time.
	FetchFeeds(ctx context.Context, urls []string) []FeedResult
}

// NewScheduler creates a new holiday scheduler.
func NewScheduler(store *Store, urls []string) *Scheduler {
	return &Scheduler{
		store:    store,
		fetcher:  NewICalFetcher(),
		urls:     urls,
		stopChan: make(chan struct{}),
		interval: dailyInterval, // Default: run daily
	}
}

// Start begins the background scheduler.
func (s *Scheduler) Start() error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return errors.New("scheduler is already running")
	}
	s.running = true
	// A fresh stop channel: Stop() closes the old one, so a restart
	// without this would spawn a fetcher that returns immediately —
	// a scheduler that reports itself running and never fetches again.
	s.stopChan = make(chan struct{})
	s.mu.Unlock()

	slog.Info("starting holiday scheduler", "urls", len(s.urls))

	// Fetch once, synchronously, before returning. Everything that
	// reads the holiday set right after startup — the cover
	// reassignment hook, the first schedule fill — must see the
	// same holidays the periodic fetcher would have loaded a moment
	// later. With an asynchronous first fetch the store is empty
	// for that window, and the working-day counts that drive the
	// rota are computed without holidays: the same date then
	// resolves to a different member depending on whether the fetch
	// had finished.
	ctx, cancel := context.WithTimeout(context.Background(), initialFetchTimeout)
	defer cancel()
	s.runFetch(ctx)

	// Start periodic fetcher
	s.wg.Go(func() {
		s.periodicFetch()
	})

	return nil
}

// ErrSchedulerNotRunning is returned when the scheduler is asked to
// stop but was never started. The server's shutdown calls Stop()
// unconditionally, and "it was not running" is not a failure.
var ErrSchedulerNotRunning = errors.New("scheduler is not running")

// Stop gracefully stops the background scheduler.
func (s *Scheduler) Stop() error {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return ErrSchedulerNotRunning
	}
	s.running = false
	s.mu.Unlock()

	slog.Info("stopping holiday scheduler")
	close(s.stopChan)
	s.wg.Wait()
	slog.Info("holiday scheduler stopped")
	return nil
}

// periodicFetch runs the fetch operation at regular intervals.
//
// The wait between two fetches is the regular interval after a
// successful fetch and a short retry after a failed one: a first
// fetch that failed leaves the store empty, and the working-day
// counts that drive the rota need the holidays.
func (s *Scheduler) periodicFetch() {
	// A panic in the worker takes the process down. It is reported
	// first, so the tracker sees the crash the orchestrator restarts
	// the container for.
	defer errreport.ReportPanic(context.Background())

	timer := time.NewTimer(s.nextFetchDelay())
	defer timer.Stop()

	for {
		select {
		case <-s.stopChan:
			return
		case <-timer.C:
			s.runFetch(context.Background())
			timer.Reset(s.nextFetchDelay())
		}
	}
}

// nextFetchDelay returns how long to wait before the next fetch: the
// regular interval after a successful fetch, a short retry after a
// failed one.
func (s *Scheduler) nextFetchDelay() time.Duration {
	s.mu.RLock()
	failed := s.lastError != nil
	interval := s.interval
	s.mu.RUnlock()

	if failed {
		return failedFetchRetryDelay
	}
	return interval
}

// runFetch performs a single fetch operation.
func (s *Scheduler) runFetch(ctx context.Context) {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	urls := s.urls
	s.mu.Unlock()

	slog.Info("running holiday fetch")

	results := s.fetcher.FetchFeeds(ctx, urls)

	// The store is updated feed by feed: a feed that failed keeps
	// the holidays it delivered last time, so a transient error
	// cannot take the national feed's holidays out of the rota.
	var errs []error
	for _, r := range results {
		if r.Err != nil {
			// The URL is not in the error: the error reaches the
			// log, the error tracker and the public status endpoint,
			// and the feed URL can carry a credential.
			errs = append(errs, fmt.Errorf("failed to fetch a holiday feed: %w", r.Err))
			continue
		}
		s.store.UpdateFeed(r.URL, r.Holidays)
	}
	s.store.RetainFeeds(urls)

	err := errors.Join(errs...)

	s.mu.Lock()
	wasFailing := s.lastError != nil
	s.lastFetch = time.Now()
	s.lastError = err
	s.mu.Unlock()

	if err != nil {
		slog.Error("error fetching holidays", "error", err)
		// Only on the transition into failure: a feed that 404s is
		// retried every minute, and the tracker would hold 1 440
		// copies of the same event a day.
		if !wasFailing {
			errreport.Capture(ctx, fmt.Errorf("holiday fetch: %w", err))
		}
		return
	}

	slog.Info("successfully updated holidays", "events", s.store.GetCount())
}

// ForceFetch manually triggers a fetch operation.
func (s *Scheduler) ForceFetch(ctx context.Context) error {
	// The check and the spawn happen under the same lock. Stop()
	// closes the stop channel and waits for the WaitGroup; a
	// ForceFetch that checked the running flag, released the lock
	// and only then added to the group could land its Add() in the
	// middle of that Wait() — and Go's WaitGroup panics on
	// "Add called concurrently with Wait".
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return errors.New("scheduler is not running")
	}

	s.wg.Go(func() {
		// The fetch runs after the request that asked for it has
		// returned, so it must not carry that request's context:
		// net/http cancels it the moment the handler is done, and the
		// fetch would die with it — the admin would be told the
		// refresh was under way while nothing was refreshed.
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), manualFetchTimeout)
		defer cancel()
		s.runFetch(fetchCtx)
	})
	s.mu.Unlock()

	return nil
}

// GetStatus returns the current status of the scheduler.
func (s *Scheduler) GetStatus() SchedulerStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return SchedulerStatus{
		Running:      s.running,
		LastFetch:    s.lastFetch,
		LastError:    s.lastError,
		URLCount:     len(s.urls),
		HolidayCount: s.store.GetCount(),
	}
}

// SchedulerStatus represents the current status of the scheduler.
type SchedulerStatus struct {
	Running      bool      `json:"running"`
	LastFetch    time.Time `json:"last_fetch"`
	LastError    error     `json:"last_error"`
	URLCount     int       `json:"url_count"`
	HolidayCount int       `json:"holiday_count"`
}

// LoadHolidayURLsFromEnv loads holiday URLs from environment variable.
func LoadHolidayURLsFromEnv() []string {
	envValue := os.Getenv("HOLIDAY_URLS")
	if envValue == "" {
		return []string{}
	}

	// Split by comma and trim whitespace
	parts := strings.Split(envValue, ",")
	urls := make([]string, 0, len(parts))

	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			urls = append(urls, trimmed)
		}
	}

	return urls
}

// ValidateHolidayURL validates that a URL is properly formatted.
func ValidateHolidayURL(url string) error {
	url = strings.TrimSpace(url)
	if url == "" {
		return errors.New("URL cannot be empty")
	}

	// Check if it looks like a URL (basic check)
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return errors.New("URL must start with http:// or https://")
	}

	return nil
}
