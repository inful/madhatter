package wfh

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// wednesday is a working day in the fake clock the settlement tests
// run under. The settlement refuses weekends, so a test that pins the
// clock to a weekday is the only way to exercise it.
func wednesday() time.Time {
	return time.Date(2026, 12, 16, 9, 0, 0, 0, time.Local)
}

// TestSettle_ConcurrentSettlementsRespectTheOnSiteFloor pins the
// on-site floor when two settlements of the same date run at once.
//
// A settlement reads how many WFH slots are free, then writes a
// verdict for each request. Two settlements at once both read the
// same free count — neither had written yet — so each approved its
// own row: two members away, one on site, and the floor of two
// broken.
//
// This is the shape of "the scheduler settles while a member reports":
// each settlement carries its own pending row.
func TestSettle_ConcurrentSettlementsRespectTheOnSiteFloor(t *testing.T) {
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	ctx := context.Background()
	service := NewService(db, testConfig())

	memberIDs := make([]string, 0, 3)
	for _, name := range []string{"Alice", "Bob", "Carol"} {
		id, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
		memberIDs = append(memberIDs, id)
	}

	synctest.Test(t, func(t *testing.T) {
		testutil.PinClock(t, wednesday())

		const day = "2026-12-16"
		pending := make([]database.WFHRequest, 0, len(memberIDs))
		for _, memberID := range memberIDs {
			_, err := db.CreateWFHRequest(ctx, memberID, day)
			require.NoError(t, err)
		}
		rows, err := db.GetWFHRequestsByDateAndStatus(ctx, day, database.WFHStatusPending)
		require.NoError(t, err)
		require.Len(t, rows, len(memberIDs))
		pending = append(pending, rows...)

		// Two settlements of the same date at once, each with one of
		// the pending rows — the shape of "the scheduler settles while
		// a member reports".
		var wg sync.WaitGroup
		errs := make([]error, 2)
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, errs[0] = service.settleDate(ctx, day, pending[:1])
		}()
		go func() {
			defer wg.Done()
			_, errs[1] = service.settleDate(ctx, day, pending[1:])
		}()
		wg.Wait()

		for i, err := range errs {
			require.NoError(t, err, "settlement #%d must not fail", i)
		}

		settled, err := db.GetWFHRequestsByDate(ctx, day)
		require.NoError(t, err)
		approved := 0
		for _, row := range settled {
			if row.Status == database.WFHStatusApproved {
				approved++
			}
		}

		// The floor: with three members and the default 50% floor, two
		// must stay on site, so exactly one may be away.
		floor := service.MinOnsiteCount(len(memberIDs))
		assert.LessOrEqual(t, approved, len(memberIDs)-floor,
			"the settlement must not approve past the on-site floor (%d approved, floor %d)", approved, floor)
	})
}

// TestSettle_TheSettlementOfADateIsExclusive pins that the
// settlement of a date is one decision. The free slots are read once
// and the verdicts are written against that reading; two settlements
// of the same date must not run at the same time, or each would
// approve its own request against the same free count.
func TestSettle_TheSettlementOfADateIsExclusive(t *testing.T) {
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	ctx := context.Background()
	service := NewService(db, testConfig())

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	synctest.Test(t, func(t *testing.T) {
		testutil.PinClock(t, wednesday())

		const day = "2026-12-16"
		_, err := db.CreateWFHRequest(ctx, aliceID, day)
		require.NoError(t, err)
		rows, err := db.GetWFHRequestsByDateAndStatus(ctx, day, database.WFHStatusPending)
		require.NoError(t, err)
		require.Len(t, rows, 1)

		// Hold the settlement lock and start a settlement: it must
		// wait rather than decide the row.
		service.settleMu.Lock()
		done := make(chan error, 1)
		go func() {
			_, settleErr := service.settleDate(ctx, day, rows)
			done <- settleErr
		}()
		// Give the settlement every chance to run: it must not get
		// past the lock.
		for range 2000 {
			stillPending, readErr := db.GetWFHRequestsByDate(ctx, day)
			require.NoError(t, readErr)
			if len(stillPending) == 1 && stillPending[0].Status != database.WFHStatusPending {
				break
			}
			runtime.Gosched()
		}

		stillPending, err := db.GetWFHRequestsByDate(ctx, day)
		require.NoError(t, err)
		for _, row := range stillPending {
			assert.Equal(t, database.WFHStatusPending, row.Status,
				"no verdict may be written while the settlement lock is held")
		}

		service.settleMu.Unlock()
		require.NoError(t, <-done)

		settled, err := db.GetWFHRequestsByDate(ctx, day)
		require.NoError(t, err)
		require.Len(t, settled, 1)
		assert.Equal(t, database.WFHStatusApproved, settled[0].Status,
			"the settlement must decide the row once the lock is released")
	})
}

// TestSettle_ADecidedRequestIsNotDecidedAgain pins that a request
// that already has a verdict keeps it. The settlement writes
// "status = ? WHERE id = ?", so a second settlement of the same row
// overwrites the first verdict and the member is told twice, with two
// different answers.
func TestSettle_ADecidedRequestIsNotDecidedAgain(t *testing.T) {
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	ctx := context.Background()
	service := NewService(db, testConfig())

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	synctest.Test(t, func(t *testing.T) {
		testutil.PinClock(t, wednesday())

		const day = "2026-12-16"
		_, err := db.CreateWFHRequest(ctx, aliceID, day)
		require.NoError(t, err)
		rows, err := db.GetWFHRequestsByDateAndStatus(ctx, day, database.WFHStatusPending)
		require.NoError(t, err)
		require.Len(t, rows, 1)

		_, err = service.settleDate(ctx, day, rows)
		require.NoError(t, err)
		settled, err := db.GetWFHRequestsByDate(ctx, day)
		require.NoError(t, err)
		require.Len(t, settled, 1)
		first := settled[0]
		require.Equal(t, database.WFHStatusApproved, first.Status, "the first settlement takes the free slot")
		firstSettled := first.SettledAt

		// The clock moves on, so a second settlement would write a
		// different settled time.
		time.Sleep(time.Minute)

		_, err = service.settleDate(ctx, day, rows)
		require.NoError(t, err)

		settled, err = db.GetWFHRequestsByDate(ctx, day)
		require.NoError(t, err)
		require.Len(t, settled, 1)
		assert.Equal(t, database.WFHStatusApproved, settled[0].Status,
			"the request must keep its verdict")
		assert.Equal(t, firstSettled, settled[0].SettledAt,
			"the request must keep its settled time — it was already decided")
	})
}

// TestSettle_LeaveConflictIsDenied pins the settlement contract: a
// member who is on leave that day cannot also be recorded as working
// from home. Before the fix the request was approved — the member
// already consumed a slot, so the capacity math never blocked their
// own request — and their quota was spent on a day they were never
// going to be in the office.
//
// The team is large enough that a free slot exists: the denial must
// come from the leave conflict, not from the capacity floor.
func TestSettle_LeaveConflictIsDenied(t *testing.T) {
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	ctx := context.Background()
	service := NewService(db, quotaTestConfig())

	names := []string{"Alice", "Bob", "Carol", "Dave", "Erin", "Frank", "Grace", "Heidi", "Ivan", "Judy"}
	var alice string
	for i, name := range names {
		id, err := db.AddTeamMember(ctx, name, fmt.Sprintf("member%d@example.com", i), nil)
		require.NoError(t, err)
		if i == 0 {
			alice = id
		}
	}

	date := pickerFutureDate(t, 1)
	seedPickerLeave(t, ctx, db, alice, date, "assigned")
	_, err := db.CreateWFHRequest(ctx, alice, date)
	require.NoError(t, err)

	require.NoError(t, service.SettlePendingRequests(ctx))

	rows, err := db.GetWFHRequestsByDate(ctx, date)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, database.WFHStatusDenied, rows[0].Status,
		"a member on leave must not be approved as WFH")
	require.NotNil(t, rows[0].DenialReason, "the denial must carry a reason")
	assert.Contains(t, *rows[0].DenialReason, "leave",
		"the denial must tell the member why")

	quota, err := service.GetQuotaStatus(ctx, alice)
	require.NoError(t, err)
	assert.Equal(t, 0, quota.Used, "a denied request must not burn the quota")
}
