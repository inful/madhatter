package wfh

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/errreport"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestScheduler_SettlementErrorIsReported pins that a failed
// settlement reaches the error tracker: without it the quota
// decisions do not happen and nobody notices.
func TestScheduler_SettlementErrorIsReported(t *testing.T) {
	tracker, dsn := testutil.NewFakeTracker(t)
	t.Setenv("SENTRY_DSN", dsn)
	require.NoError(t, errreport.Init())
	t.Cleanup(func() {
		t.Setenv("SENTRY_DSN", "")
		require.NoError(t, errreport.Init())
	})

	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	t.Cleanup(cleanup)

	// The settlement reads the pending requests; dropping the column
	// that read selects makes it fail, while the purge — which only
	// touches the date — keeps working. That way the event below can
	// only come from the settlement.
	_, err := db.ExecContext(ctx, "ALTER TABLE wfh_requests DROP COLUMN denial_reason")
	require.NoError(t, err)

	scheduler := NewScheduler(NewService(db, testConfig()))
	scheduler.runSettle(ctx)

	tracker.Flush()
	envelopes := tracker.Received()
	require.Len(t, envelopes, 1, "the failed settlement must produce exactly one event")
	assert.Contains(t, envelopes[0], "denial_reason",
		"the event must carry the settlement error")
}

// TestScheduler_PurgeErrorIsReported pins that a failed past-period
// purge reaches the error tracker: without it the table grows without
// bound.
func TestScheduler_PurgeErrorIsReported(t *testing.T) {
	tracker, dsn := testutil.NewFakeTracker(t)
	t.Setenv("SENTRY_DSN", dsn)
	require.NoError(t, errreport.Init())
	t.Cleanup(func() {
		t.Setenv("SENTRY_DSN", "")
		require.NoError(t, errreport.Init())
	})

	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	t.Cleanup(cleanup)

	svc := NewService(db, testConfig())

	// A row from before the previous period: the purge has something
	// to delete, so the trigger below actually fires.
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	cutoff, err := svc.previousPeriodStart(time.Now().UTC())
	require.NoError(t, err)
	_, err = db.GetQueries().CreateWFHRequest(ctx, sqlc.CreateWFHRequestParams{
		ID:       "scheduler-purge-report-target",
		MemberID: memberID,
		Date:     cutoff.AddDate(0, 0, -5),
	})
	require.NoError(t, err)

	// The purge deletes the rows of the past periods. A trigger that
	// aborts the delete fails the purge alone: the settlement reads
	// and updates, it does not delete.
	_, err = db.ExecContext(ctx, `
		CREATE TRIGGER block_purge BEFORE DELETE ON wfh_requests
		BEGIN
			SELECT RAISE(ABORT, 'purge is blocked');
		END;`)
	require.NoError(t, err)

	scheduler := NewScheduler(svc)
	scheduler.runSettle(ctx)

	tracker.Flush()
	envelopes := tracker.Received()
	require.Len(t, envelopes, 1, "the failed purge must produce exactly one event")
	assert.Contains(t, envelopes[0], "purge is blocked",
		"the event must carry the purge error")
}

func TestScheduler_StartStopAndSettle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		db, cleanup := setupWFHTestDB(t)
		t.Cleanup(cleanup)

		cfg := testConfig()
		cfg.MinOnsitePercentage = 0
		cfg.MinOnsiteAbsolute = 0
		cfg.SettlementDays = 14
		svc := NewService(db, cfg)

		memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
		require.NoError(t, err)
		// The bubble's clock starts on a Saturday, and a weekend request
		// is refused at the data layer — so the fixture uses a business day.
		date := testutil.NextBusinessDay(time.Now().UTC()).Format("2006-01-02")
		request, err := db.CreateWFHRequest(ctx, memberID, date)
		require.NoError(t, err)

		scheduler := NewScheduler(svc)
		scheduler.interval = time.Millisecond

		require.NoError(t, scheduler.Start())
		require.Error(t, scheduler.Start())

		synctest.Wait()

		updated, err := db.GetWFHRequestByID(ctx, request.ID)
		require.NoError(t, err)
		assert.Equal(t, database.WFHStatusApproved, updated.Status)

		scheduler.Stop()
		assert.False(t, scheduler.running)

		// The second request must land on a different day: the first
		// one already took the Monday.
		secondDay := testutil.NextBusinessDays(time.Now().UTC(), 2)[1].Format("2006-01-02")
		request2, err := db.CreateWFHRequest(ctx, memberID, secondDay)
		require.NoError(t, err)

		require.NoError(t, scheduler.Start())
		synctest.Wait()

		updated2, err := db.GetWFHRequestByID(ctx, request2.ID)
		require.NoError(t, err)
		assert.Equal(t, database.WFHStatusApproved, updated2.Status)

		scheduler.Stop()
	})
}

// TestScheduler_PurgesPastPeriodsWhenEnabled verifies that the scheduler
// runs the past-period purge after settle when both WFH and PurgeEnabled
// are on. Uses synctest so the ticker-driven tick happens deterministically.
func TestScheduler_PurgesPastPeriodsWhenEnabled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		db, cleanup := setupWFHTestDB(t)
		t.Cleanup(cleanup)

		cfg := testConfig()
		cfg.SettlementDays = 14
		svc := NewService(db, cfg)
		require.True(t, svc.IsPurgeEnabled(), "precondition: default config enables purge")

		memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
		require.NoError(t, err)

		// Compute the cutoff from the bubble clock so the test is
		// independent of when synctest starts. Anything earlier is
		// guaranteed to be in the strictly-past band.
		cutoff, err := svc.previousPeriodStart(time.Now().UTC())
		require.NoError(t, err)
		pastDate := cutoff.AddDate(0, 0, -5)
		_, err = db.GetQueries().CreateWFHRequest(ctx, sqlc.CreateWFHRequestParams{
			ID:       "scheduler-purge-target",
			MemberID: memberID,
			Date:     pastDate,
		})
		require.NoError(t, err)

		scheduler := NewScheduler(svc)
		scheduler.interval = time.Millisecond

		require.NoError(t, scheduler.Start())
		synctest.Wait()
		scheduler.Stop()

		// The past row must be gone after one settle+purge tick.
		_, err = db.GetWFHRequestByID(ctx, "scheduler-purge-target")
		require.ErrorIs(t, err, database.ErrWFHNotFound,
			"scheduler must purge the past row on the first tick")
	})
}

// TestScheduler_SkipsPurgeWhenPurgeDisabled verifies the scheduler
// honors the PurgeEnabled=false opt-out and leaves historical rows in
// place even though settlement still runs.
func TestScheduler_SkipsPurgeWhenPurgeDisabled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		db, cleanup := setupWFHTestDB(t)
		t.Cleanup(cleanup)

		cfg := testConfig()
		cfg.PurgeEnabled = false
		svc := NewService(db, cfg)
		require.False(t, svc.IsPurgeEnabled())

		memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
		require.NoError(t, err)

		cutoff, err := svc.previousPeriodStart(time.Now().UTC())
		require.NoError(t, err)
		pastDate := cutoff.AddDate(0, 0, -5)
		_, err = db.GetQueries().CreateWFHRequest(ctx, sqlc.CreateWFHRequestParams{
			ID:       "scheduler-purge-skip",
			MemberID: memberID,
			Date:     pastDate,
		})
		require.NoError(t, err)

		scheduler := NewScheduler(svc)
		scheduler.interval = time.Millisecond

		require.NoError(t, scheduler.Start())
		synctest.Wait()
		scheduler.Stop()

		// Past row must still exist — purge is opted out.
		_, err = db.GetWFHRequestByID(ctx, "scheduler-purge-skip")
		require.NoError(t, err, "purge-disabled scheduler must not delete past rows")
	})
}

// TestScheduler_PeriodicTickFires verifies the periodic path — not just
// the immediate-on-Start tick. It uses synctest to advance the bubble
// clock past one ticker interval and asserts that runSettle was called
// at least twice. Without this test, the periodicSettle goroutine could
// silently break (e.g. a refactor that swallows the ticker.C case)
// without any test failing.
func TestScheduler_PeriodicTickFires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, cleanup := setupWFHTestDB(t)
		t.Cleanup(cleanup)

		cfg := testConfig()
		cfg.MinOnsitePercentage = 0
		cfg.MinOnsiteAbsolute = 0
		cfg.SettlementDays = 14
		svc := NewService(db, cfg)

		scheduler := NewScheduler(svc)
		// 1h interval — long enough that synctest.Wait() after Start
		// does not advance the clock past the periodic tick on its
		// own, but short enough that the test stays fast under
		// time.Sleep.
		scheduler.interval = time.Hour

		require.NoError(t, scheduler.Start())
		synctest.Wait()

		// Immediate tick ran once. Any subsequent ticks are periodic.
		require.Equal(t, int64(1), scheduler.ticks.Load(),
			"start must trigger exactly one immediate runSettle")

		// Advance the bubble clock past the first ticker interval.
		// time.Sleep in a synctest bubble advances the fake clock and
		// waits for the ticker goroutine to reach a stable point, so
		// the periodic runSettle has executed by the time we read.
		time.Sleep(time.Hour + time.Millisecond)
		synctest.Wait()
		require.GreaterOrEqual(t, scheduler.ticks.Load(), int64(2),
			"periodic ticker must fire runSettle after the interval elapses")

		// One more interval — verify the loop keeps firing rather than
		// exiting after the first tick.
		time.Sleep(time.Hour + time.Millisecond)
		synctest.Wait()
		require.GreaterOrEqual(t, scheduler.ticks.Load(), int64(3),
			"ticker must keep firing across multiple intervals")

		scheduler.Stop()

		// No further ticks after Stop.
		finalTicks := scheduler.ticks.Load()
		time.Sleep(time.Hour + time.Millisecond)
		synctest.Wait()
		require.Equal(t, finalTicks, scheduler.ticks.Load(),
			"no ticks must fire after Stop closes stopChan")
	})
}
