package wfh

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/notify"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lockProbeNotifier records whether the settlement lock was held when
// the notification fired.
//
// The notification writes to the outbox, and that write is a database
// write: firing it while the settlement lock is held keeps the single
// SQLite writer busy for the whole batch, and every contended
// statement inside it waits — the member's "I'm WFH today" button
// queues behind the batch.
type lockProbeNotifier struct {
	service *Service
	mu      sync.Mutex
	locked  bool
}

func (n *lockProbeNotifier) WFHStateChanged(_ context.Context, _ notify.WFHEvent) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.service.settleMu.TryLock() {
		n.service.settleMu.Unlock()
		return
	}
	n.locked = true
}

func (n *lockProbeNotifier) SwapRequested(_ context.Context, _ notify.SwapEvent)  {}
func (n *lockProbeNotifier) SwapAccepted(_ context.Context, _ notify.SwapEvent)   {}
func (n *lockProbeNotifier) SwapRejected(_ context.Context, _ notify.SwapEvent)   {}
func (n *lockProbeNotifier) SwapCancelled(_ context.Context, _ notify.SwapEvent)  {}
func (n *lockProbeNotifier) CoverAssigned(_ context.Context, _ notify.CoverEvent) {}
func (n *lockProbeNotifier) UserPendingApproval(_ context.Context, _ notify.UserPendingApprovalEvent) {
}
func (n *lockProbeNotifier) LeaveApproved(_ context.Context, _ notify.LeaveEvent) {}
func (n *lockProbeNotifier) LeaveDenied(_ context.Context, _ notify.LeaveEvent)   {}

// TestSettle_AFailedWriteDoesNotCostTheSlot pins that a request whose
// approval write failed does not use up the free slot.
//
// The settlement counted the request as approved before the write, so
// a failed write — a busy database, a full disk — still cost the slot:
// the next request in the queue was denied with "On-site coverage
// would drop below the minimum" although the floor was never near.
func TestSettle_AFailedWriteDoesNotCostTheSlot(t *testing.T) {
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	ctx := context.Background()
	service := NewService(db, testConfig())

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)

	synctest.Test(t, func(t *testing.T) {
		testutil.PinClock(t, wednesday())

		const day = "2026-12-16"
		aliceReq, err := db.CreateWFHRequest(ctx, aliceID, day)
		require.NoError(t, err)
		bobReq, err := db.CreateWFHRequest(ctx, bobID, day)
		require.NoError(t, err)

		// Alice's row cannot be written: the trigger aborts the
		// update the way a busy database would.
		_, err = db.ExecContext(ctx, `
			CREATE TRIGGER fail_alice BEFORE UPDATE OF status ON wfh_requests
			WHEN OLD.id = '`+aliceReq.ID+`'
			BEGIN SELECT RAISE(ABORT, 'write failed'); END`)
		require.NoError(t, err)

		require.NoError(t, service.SettlePendingRequests(ctx))

		alice, err := db.GetWFHRequestByID(ctx, aliceReq.ID)
		require.NoError(t, err)
		assert.Equal(t, database.WFHStatusPending, alice.Status,
			"the failed write must leave the request pending")

		bob, err := db.GetWFHRequestByID(ctx, bobReq.ID)
		require.NoError(t, err)
		assert.Equal(t, database.WFHStatusApproved, bob.Status,
			"the failed write must not cost the next request its slot")
	})
}

// TestSettle_TheNotificationFiresOutsideTheLock pins that the
// settlement tells the members after it has released its lock.
func TestSettle_TheNotificationFiresOutsideTheLock(t *testing.T) {
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	ctx := context.Background()
	service := NewService(db, testConfig())

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	notifier := &lockProbeNotifier{service: service}
	service.SetNotifier(notifier)

	synctest.Test(t, func(t *testing.T) {
		testutil.PinClock(t, wednesday())

		const day = "2026-12-16"
		_, err := db.CreateWFHRequest(ctx, aliceID, day)
		require.NoError(t, err)

		require.NoError(t, service.SettlePendingRequests(ctx))

		notifier.mu.Lock()
		defer notifier.mu.Unlock()
		assert.False(t, notifier.locked,
			"the notification must not be fired while the settlement lock is held")
	})
}

// TestSettle_TheVerdictIsAtomicInTheDatabase pins that two processes
// cannot both take the same slot.
//
// The CLI settles in another process, so the in-process lock does not
// help: the free slots are read in one process and the verdict is
// written in another. The verdict is written with a WHERE clause that
// counts the rows already approved for the date, so the database
// makes the decision.
func TestSettle_TheVerdictIsAtomicInTheDatabase(t *testing.T) {
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	ctx := context.Background()
	service := NewService(db, testConfig())

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)

	synctest.Test(t, func(t *testing.T) {
		testutil.PinClock(t, wednesday())

		const day = "2026-12-16"
		aliceReq, err := db.CreateWFHRequest(ctx, aliceID, day)
		require.NoError(t, err)
		bobReq, err := db.CreateWFHRequest(ctx, bobID, day)
		require.NoError(t, err)

		// Three members with a floor of two: one free slot.
		cohort, err := service.NewCohort(ctx, day)
		require.NoError(t, err)
		availableSlots, maxApproved := service.settlementBounds(cohort)
		require.Equal(t, 1, availableSlots)
		require.Equal(t, 1, maxApproved)

		// Two processes settle the same date at the same time, each
		// with its own pending row.
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = service.writeSettlementVerdicts(ctx, day, []database.WFHRequest{*aliceReq},
				map[string]bool{aliceReq.ID: true}, cohort.OnLeave, availableSlots, maxApproved, "denied")
		}()
		go func() {
			defer wg.Done()
			_, _ = service.writeSettlementVerdicts(ctx, day, []database.WFHRequest{*bobReq},
				map[string]bool{bobReq.ID: true}, cohort.OnLeave, availableSlots, maxApproved, "denied")
		}()
		wg.Wait()

		approved := 0
		for _, id := range []string{aliceReq.ID, bobReq.ID} {
			row, err := db.GetWFHRequestByID(ctx, id)
			require.NoError(t, err)
			if row.Status == database.WFHStatusApproved {
				approved++
			}
		}
		assert.Equal(t, 1, approved, "the free slot may only be taken once")
	})
}

// TestSettle_TheVerdictsOfADateLandInOneTransaction pins that the
// verdicts for one date are written inside one transaction.
//
// A crash between two verdicts left the date half-settled: some
// requests approved, the rest pending, and an approved row could sit
// un-notified for ever because the next tick does not re-fire it. One
// transaction per date means the date is either decided or not
// decided.
//
// A write that FAILS is a different thing: it leaves that one request
// pending and the next request in the queue keeps its slot (the
// contract TestSettle_AFailedWriteDoesNotCostTheSlot pins). So the
// failure here is injected on the last request, and the earlier
// verdicts must survive it.
func TestSettle_TheVerdictsOfADateLandInOneTransaction(t *testing.T) {
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	ctx := context.Background()
	service := NewService(db, testConfig())

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	carolID, err := db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)

	day := testutil.NextBusinessDay(time.Now().UTC()).Format("2006-01-02")
	aliceReq, err := db.CreateWFHRequest(ctx, aliceID, day)
	require.NoError(t, err)
	bobReq, err := db.CreateWFHRequest(ctx, bobID, day)
	require.NoError(t, err)
	carolReq, err := db.CreateWFHRequest(ctx, carolID, day)
	require.NoError(t, err)

	// A trigger that aborts the verdict for one of the requests —
	// the injected failure. The id goes in through a table because a
	// trigger body may not use bind variables.
	_, err = db.ExecContext(ctx, `CREATE TABLE fail_ids (id TEXT)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO fail_ids (id) VALUES (?)`, carolReq.ID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `CREATE TRIGGER fail_verdict BEFORE UPDATE ON wfh_requests
		WHEN NEW.id IN (SELECT id FROM fail_ids) BEGIN SELECT RAISE(ABORT, 'injected failure'); END;`)
	require.NoError(t, err)

	// The settlement does not fail: the one request whose write failed
	// stays pending, and the others keep their verdicts.
	_, err = service.settleDate(ctx, day, []database.WFHRequest{*aliceReq, *bobReq, *carolReq})
	require.NoError(t, err, "one failed write must not fail the whole date")

	// The failed request is still pending — the next tick decides it.
	carol, err := db.GetWFHRequestByID(ctx, carolReq.ID)
	require.NoError(t, err)
	assert.Equal(t, database.WFHStatusPending, carol.Status,
		"the request whose write failed stays pending")

	// The other verdicts landed: the date is decided, not half
	// settled.
	for _, id := range []string{aliceReq.ID, bobReq.ID} {
		row, err := db.GetWFHRequestByID(ctx, id)
		require.NoError(t, err)
		assert.NotEqual(t, database.WFHStatusPending, row.Status,
			"the other verdicts of the date must land with the transaction")
	}
}
