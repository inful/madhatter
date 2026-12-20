package holiday

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestScheduler_PartialFetchKeepsTheFailedFeedsHolidays pins the
// per-feed behavior: a feed that fails to fetch keeps the holidays
// it delivered last time.
//
// Before the fix the store held one flat set that every fetch
// replaced. With HOLIDAY_URLS=https://national.ics,https://company.ics
// one HTTP 500 from the national feed left the store holding only
// the company feed's holidays: Christmas and New Year stopped being
// holidays, the rota handed out duty on them, and the damage lasted
// until that feed next succeeded (up to a day, or for ever if it
// kept failing).
func TestScheduler_PartialFetchKeepsTheFailedFeedsHolidays(t *testing.T) {
	store := NewStore()
	fetcher := &stubFetcher{feeds: map[string]FeedResult{
		"https://national": {Holidays: []Holiday{{Date: "2026-12-25", Name: "Christmas"}}},
		"https://company":  {Holidays: []Holiday{{Date: "2026-01-01", Name: "New Year"}}},
	}}

	sched := NewScheduler(store, []string{"https://national", "https://company"})
	sched.fetcher = fetcher
	t.Cleanup(func() { _ = sched.Stop() })

	require.NoError(t, sched.Start())
	require.Equal(t, 2, store.GetCount(), "both feeds' holidays are stored")

	// The national feed starts failing.
	fetcher.setFeed("https://national", FeedResult{Err: errors.New("unexpected status code 500")})

	before := sched.GetStatus().LastFetch
	require.NoError(t, sched.ForceFetch(context.Background()))
	require.Eventually(t, func() bool {
		return sched.GetStatus().LastFetch.After(before)
	}, 2*time.Second, 10*time.Millisecond)

	christmas, ok := store.GetHoliday("2026-12-25")
	require.True(t, ok, "a failed feed keeps the holidays it delivered last time")
	assert.Equal(t, "Christmas", christmas.Name)

	newYear, ok := store.GetHoliday("2026-01-01")
	require.True(t, ok, "the feed that answered still contributes its holidays")
	assert.Equal(t, "New Year", newYear.Name)

	assert.Equal(t, 2, store.GetCount())
}

// TestScheduler_RetriesSoonAfterAFailedFirstFetch pins that a failed
// first fetch is retried long before the daily interval.
//
// The first fetch runs synchronously during Start; the periodic
// fetcher's first tick was a day later. A failed first fetch
// therefore left the process running with no holidays for a day, and
// the cover reassignment hook and the first schedule fill computed
// their working-day counts without them.
func TestScheduler_RetriesSoonAfterAFailedFirstFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fetcher := &stubFetcher{err: errors.New("network unreachable")}
		sched := &Scheduler{
			store:    NewStore(),
			fetcher:  fetcher,
			urls:     []string{"https://national"},
			stopChan: make(chan struct{}),
			interval: 24 * time.Hour,
		}

		require.NoError(t, sched.Start())
		synctest.Wait()
		require.Equal(t, int32(1), fetcher.calls.Load(), "the first fetch runs during Start")

		// The retry must not wait for the daily interval.
		time.Sleep(2 * failedFetchRetryDelay)
		synctest.Wait()

		assert.Greater(t, fetcher.calls.Load(), int32(1),
			"a failed fetch must be retried soon, not after the daily interval")

		require.NoError(t, sched.Stop())
	})
}

// TestScheduler_SuccessfulFetchWaitsTheFullInterval pins the other
// half of the rule: a fetch that worked waits the regular interval
// before the next one.
func TestScheduler_SuccessfulFetchWaitsTheFullInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fetcher := &stubFetcher{feeds: map[string]FeedResult{
			"https://national": {Holidays: []Holiday{{Date: "2026-12-25", Name: "Christmas"}}},
		}}
		sched := &Scheduler{
			store:    NewStore(),
			fetcher:  fetcher,
			urls:     []string{"https://national"},
			stopChan: make(chan struct{}),
			interval: 24 * time.Hour,
		}

		require.NoError(t, sched.Start())
		synctest.Wait()
		require.Equal(t, int32(1), fetcher.calls.Load())

		time.Sleep(2 * failedFetchRetryDelay)
		synctest.Wait()

		assert.Equal(t, int32(1), fetcher.calls.Load(),
			"a successful fetch waits the regular interval")

		require.NoError(t, sched.Stop())
	})
}

// TestStore_WorkingDatesDropTheHoliday pins that a date the operator
// declared a working day is not in the merged holiday set, while the
// rest of the feed's holidays survive.
//
// The public holiday feed calls 24 and 31 December holidays. The
// workplace works them, so they must not be skipped by the rota.
func TestStore_WorkingDatesDropTheHoliday(t *testing.T) {
	store := NewStore()
	store.UpdateFeed("https://national", []Holiday{
		{Date: "2026-12-24", Name: "Christmas Eve"},
		{Date: "2026-12-25", Name: "Christmas Day"},
	})
	require.Equal(t, 2, store.GetCount())

	store.SetWorkingDates(ParseWorkingDates("12-24"))

	assert.False(t, store.IsHoliday("2026-12-24"), "a working day is not a holiday")
	_, ok := store.GetHoliday("2026-12-24")
	assert.False(t, ok)
	assert.True(t, store.IsHoliday("2026-12-25"), "the other holidays of the feed survive")
	assert.Equal(t, 1, store.GetCount(), "the count reflects the drop")

	// A later fetch must not put the working day back.
	store.UpdateFeed("https://national", []Holiday{
		{Date: "2026-12-24", Name: "Christmas Eve"},
		{Date: "2026-12-25", Name: "Christmas Day"},
	})
	assert.False(t, store.IsHoliday("2026-12-24"), "every rebuild drops the working day")
	assert.Equal(t, 1, store.GetCount())
}

// TestStore_RetainFeedsDropsTheRemovedFeeds pins that a URL removed
// from HOLIDAY_URLS stops contributing holidays.
func TestStore_RetainFeedsDropsTheRemovedFeeds(t *testing.T) {
	store := NewStore()
	store.UpdateFeed("https://national", []Holiday{{Date: "2026-12-25", Name: "Christmas"}})
	store.UpdateFeed("https://company", []Holiday{{Date: "2026-01-01", Name: "New Year"}})
	require.Equal(t, 2, store.GetCount())

	store.RetainFeeds([]string{"https://national"})

	assert.Equal(t, 1, store.GetCount())
	_, ok := store.GetHoliday("2026-01-01")
	assert.False(t, ok, "the removed feed's holidays are gone")
	_, ok = store.GetHoliday("2026-12-25")
	assert.True(t, ok, "the kept feed's holidays stay")
}
