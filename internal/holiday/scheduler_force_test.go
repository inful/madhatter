package holiday

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingFetcher records the contexts it is called with. The first
// call (the startup fetch) returns at once; the later ones wait for
// release, so a test can hold a fetch open.
type countingFetcher struct {
	mu        sync.Mutex
	contexts  []context.Context
	releaseCh chan struct{}
	// started is closed when the second call (the manual refresh)
	// begins, so a test can wait for it instead of guessing.
	started   chan struct{}
	startOnce sync.Once
}

func (f *countingFetcher) FetchFeeds(ctx context.Context, urls []string) []FeedResult {
	f.mu.Lock()
	f.contexts = append(f.contexts, ctx)
	first := len(f.contexts) == 1
	f.mu.Unlock()

	if first {
		return []FeedResult{{URL: urls[0], Holidays: []Holiday{{Name: "Test Day", Date: "2026-12-25"}}}}
	}
	f.startOnce.Do(func() { close(f.started) })
	if f.releaseCh != nil {
		select {
		case <-f.releaseCh:
		case <-ctx.Done():
			return []FeedResult{{URL: urls[0], Err: ctx.Err()}}
		}
	}
	return []FeedResult{{URL: urls[0], Holidays: []Holiday{{Name: "Test Day", Date: "2026-12-25"}}}}
}

func (f *countingFetcher) lastContext() context.Context {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.contexts) == 0 {
		return nil
	}
	return f.contexts[len(f.contexts)-1]
}

// TestForceFetch_SurvivesTheRequestThatAskedForIt pins that a manual
// refresh keeps working after the request that asked for it has
// returned.
//
// The fetch ran with the HTTP request's context. net/http cancels
// that context the moment the handler is done, so the fetch died with
// it: the admin got "Holiday refresh initiated successfully" and the
// holiday set was never refreshed.
func TestForceFetch_SurvivesTheRequestThatAskedForIt(t *testing.T) {
	store := NewStore()
	fetcher := &countingFetcher{releaseCh: make(chan struct{}), started: make(chan struct{})}
	s := NewScheduler(store, []string{"https://example.com/holidays.ics"})
	s.fetcher = fetcher
	require.NoError(t, s.Start())
	t.Cleanup(func() { _ = s.Stop() })

	// The request that asks for the refresh.
	reqCtx, cancelReq := context.WithCancel(context.Background())

	forced := make(chan error, 1)
	go func() { forced <- s.ForceFetch(reqCtx) }()

	// Wait for the refresh's fetch to start — not for a guess about
	// how long the goroutine takes.
	select {
	case <-fetcher.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the refresh never started")
	}

	// The handler returns: net/http cancels the request context.
	cancelReq()

	// Let the fetch run to its end.
	close(fetcher.releaseCh)

	select {
	case err := <-forced:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the refresh never finished")
	}

	// The fetch's context must not be the request's: a cancelled
	// request context would abort it.
	ctx := fetcher.lastContext()
	require.NotNil(t, ctx, "the fetch must have run")
	assert.NoError(t, ctx.Err(), "the fetch's context must not be cancelled with the request")
}
