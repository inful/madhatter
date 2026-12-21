package database

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateApprovedRecurringWFHRequest(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	future := time.Now().UTC().AddDate(0, 0, 10).Format("2006-01-02")

	t.Run("creates approved recurring row", func(t *testing.T) {
		settledAt := time.Now().UTC()
		require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, memberID, future, settledAt))

		row, err := db.GetWFHRequestByID(ctx, "")
		_ = row
		_ = err
		// The materializer's job is the insert; round-trip via list.
		rows, err := db.GetWFHRequestsByMember(ctx, memberID)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, future, rows[0].Date)
		assert.Equal(t, WFHStatusApproved, rows[0].Status)
		assert.True(t, rows[0].IsRecurring)
	})

	t.Run("duplicate date returns ErrWFHDuplicateRequest", func(t *testing.T) {
		// Different member, same date — not a duplicate by (member, date).
		otherMemberID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
		require.NoError(t, err)
		// (member, future) doesn't exist for Bob; should succeed.
		require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, otherMemberID, future, time.Now().UTC()))

		// Same (member, future) twice — duplicate.
		err = db.CreateApprovedRecurringWFHRequest(ctx, otherMemberID, future, time.Now().UTC())
		require.ErrorIs(t, err, ErrWFHDuplicateRequest)
	})

	t.Run("past date returns ErrWFHDatePassed", func(t *testing.T) {
		past := time.Now().UTC().AddDate(0, 0, -3).Format("2006-01-02")
		err := db.CreateApprovedRecurringWFHRequest(ctx, memberID, past, time.Now().UTC())
		require.ErrorIs(t, err, ErrWFHDatePassed)
	})

	t.Run("invalid date returns ErrWFHInvalidDate", func(t *testing.T) {
		err := db.CreateApprovedRecurringWFHRequest(ctx, memberID, "not-a-date", time.Now().UTC())
		require.ErrorIs(t, err, ErrWFHInvalidDate)
	})
}

func TestHasWFHRequestOnDate(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// A business day: the data layer refuses a weekend request.
	future := testutil.NextBusinessDay(time.Now().UTC().AddDate(0, 0, 10)).Format("2006-01-02")

	t.Run("no row returns false", func(t *testing.T) {
		exists, err := db.HasWFHRequestOnDate(ctx, memberID, future)
		require.NoError(t, err)
		assert.False(t, exists)
	})

	t.Run("any row returns true", func(t *testing.T) {
		_, err := db.CreateWFHRequest(ctx, memberID, future)
		require.NoError(t, err)
		exists, err := db.HasWFHRequestOnDate(ctx, memberID, future)
		require.NoError(t, err)
		assert.True(t, exists)
	})

	t.Run("withdrawn row still returns true", func(t *testing.T) {
		// Create then withdraw; the row persists with status=withdrawn,
		// so HasWFHRequestOnDate returns true and the materializer will
		// skip it. The date is a weekday: a weekend request is refused
		// at the data layer.
		d := nextWeekday(time.Now().UTC(), time.Tuesday).Format("2006-01-02")
		req, err := db.CreateWFHRequest(ctx, memberID, d)
		require.NoError(t, err)
		require.NoError(t, db.UpdateWFHRequestStatus(ctx, req.ID, WFHStatusApproved))
		require.NoError(t, db.WithdrawOwnWFHRequest(ctx, req.ID, memberID))

		exists, err := db.HasWFHRequestOnDate(ctx, memberID, d)
		require.NoError(t, err)
		assert.True(t, exists)
	})
}

// TestGetWFHRequestsVoluntaryInPeriod_ExcludesAssigned pins the
// quota/picker math split: GetWFHRequestsVoluntaryInPeriod must
// exclude rows with origin='assigned', while the original
// GetWFHRequestsUsedInPeriod keeps them. The picker (step 6 of
// plans/assigned-wfh-plan.md) and the user-facing quota counter
// read from the voluntary-only query; the on-site-floor math in
// the existing settlement path reads from the original. The
// underlying SQLC query uses a literal 'assigned' filter, not a
// "everything except ad_hoc", so swapping the seat-cap picker on
// (origin='assigned') doesn't accidentally start excluding
// admin-marked or recurring rows.
func TestGetWFHRequestsVoluntaryInPeriod_ExcludesAssigned(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// 2 voluntary WFHs in the same period.
	//
	// The four rows the period must hold are four distinct business
	// days: the data layer refuses a weekend request, and the period
	// window below spans exactly those four days.
	days := testutil.NextBusinessDays(time.Now().UTC(), 4)
	d1 := days[0].Format("2006-01-02")
	d2 := days[1].Format("2006-01-02")
	_, err = db.CreateWFHRequest(ctx, memberID, d1)
	require.NoError(t, err)
	_, err = db.CreateWFHRequest(ctx, memberID, d2)
	require.NoError(t, err)

	// 1 admin-marked WFH on d3. Admin marks use origin='ad_hoc' (the
	// default); only the seat-cap picker inserts origin='assigned'.
	d3 := days[2].Format("2006-01-02")
	require.NoError(t, db.MarkAdminWFH(ctx, "ignored-row-id", memberID, d3, ""))

	// 1 system-assigned WFH on d4. The picker (step 6) inserts these;
	// for the test we insert directly via ExecContext because no
	// public method exists yet. origin='assigned' is the marker.
	d4 := days[3].Format("2006-01-02")
	assignedID := "test-assigned-" + t.Name()
	_, err = db.ExecContext(ctx,
		`INSERT INTO wfh_requests (id, member_id, date, status, origin)
		 VALUES (?, ?, ?, 'approved', 'assigned')`,
		assignedID, memberID, d4)
	require.NoError(t, err)

	periodStart := d1
	periodEnd := d4

	// The original query counts everything (voluntary + admin-marked
	// + assigned): 4 rows. Admin-marked is 'ad_hoc' so it's counted.
	all, err := db.GetWFHRequestsUsedInPeriod(ctx, memberID, periodStart, periodEnd)
	require.NoError(t, err)
	require.Len(t, all, 4, "GetWFHRequestsUsedInPeriod counts every approved/pending row regardless of origin")

	// The voluntary query excludes only origin='assigned': 3 rows
	// (2 voluntary + 1 admin-marked). Admin-marked is origin='ad_hoc'
	// so it remains counted — admin marks are user-facing WFHs that
	// should burn quota (the admin-override feature is explicit,
	// unlike system-assigned which is invisible to the user).
	voluntary, err := db.GetWFHRequestsVoluntaryInPeriod(ctx, memberID, periodStart, periodEnd)
	require.NoError(t, err)
	require.Len(t, voluntary, 3,
		"GetWFHRequestsVoluntaryInPeriod must exclude origin='assigned' only; admin-marked (origin='ad_hoc') still counts")

	// Sanity: the assigned row is in `all` but not in `voluntary`.
	var foundInAll, foundInVoluntary bool
	for _, r := range all {
		if r.Origin == "assigned" {
			foundInAll = true
		}
	}
	for _, r := range voluntary {
		if r.Origin == "assigned" {
			foundInVoluntary = true
		}
	}
	assert.True(t, foundInAll, "origin='assigned' row must appear in GetWFHRequestsUsedInPeriod")
	assert.False(t, foundInVoluntary, "origin='assigned' row must NOT appear in GetWFHRequestsVoluntaryInPeriod")
}

// TestWithdrawAssignedWFH_ReturnsErrWFHAssigned pins the
// withdraw-gate from step 5 of plans/assigned-wfh-plan.md.
// origin IN ('assigned', 'swap') must surface as
// ErrWFHAssigned — the WFH list page's withdraw button is
// already hidden in this case, but the gate is defense in
// depth so a tampered POST or direct DB write doesn't
// silently mutate a system-allocated WFH day. The cap is
// preserved by the swap path (one out, one in); plain
// withdrawal would drop the on-site count below the
// seat-cap math.
func TestWithdrawAssignedWFH_ReturnsErrWFHAssigned(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	future := time.Now().UTC().AddDate(0, 0, 5).Format("2006-01-02")

	// Insert an assigned row directly via ExecContext. The
	// public API (Service.SetWFHForDate / picker) is what writes
	// these in production; for the test we exercise the
	// storage layer directly so the gate is the only
	// thing under test.
	assignedID := "test-assigned-withdraw"
	_, err = db.ExecContext(ctx,
		`INSERT INTO wfh_requests (id, member_id, date, status, origin)
		 VALUES (?, ?, ?, 'approved', 'assigned')`,
		assignedID, memberID, future)
	require.NoError(t, err)

	// Self-withdraw must fail with the dedicated sentinel.
	err = db.WithdrawOwnWFHRequest(ctx, assignedID, memberID)
	require.ErrorIs(t, err, ErrWFHAssigned)

	// Admin-withdraw (WithdrawWFHRequest) must also fail.
	err = db.WithdrawWFHRequest(ctx, assignedID, "admin-1")
	require.ErrorIs(t, err, ErrWFHAssigned)

	// Sanity: the row is still approved.
	row, err := db.GetWFHRequestByID(ctx, assignedID)
	require.NoError(t, err)
	require.Equal(t, WFHStatusApproved, row.Status,
		"failed withdraw must not mutate the row's status")
}

// TestWithdrawSwapWFH_ReturnsErrWFHAssigned pins the second
// half of the gate: a swap target's WFH (origin='swap') also
// cannot be withdrawn directly. The swap itself can be
// cancelled (different mechanism) but a direct withdraw
// would break the cap invariant the swap is designed to
// preserve.
func TestWithdrawSwapWFH_ReturnsErrWFHAssigned(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	future := time.Now().UTC().AddDate(0, 0, 5).Format("2006-01-02")
	swapID := "test-swap-withdraw"
	_, err = db.ExecContext(ctx,
		`INSERT INTO wfh_requests (id, member_id, date, status, origin)
		 VALUES (?, ?, ?, 'approved', 'swap')`,
		swapID, memberID, future)
	require.NoError(t, err)

	err = db.WithdrawOwnWFHRequest(ctx, swapID, memberID)
	require.ErrorIs(t, err, ErrWFHAssigned)
}

// TestWithdrawVoluntaryWFH_Succeeds ensures the gate is
// scoped correctly: only origin IN ('assigned', 'swap') is
// blocked. origin IN ('ad_hoc', 'recurring') still allows
// normal withdrawal. This test would have failed before the
// gate landed (origin field absent) — the migration's
// DEFAULT 'ad_hoc' plus the backfill to 'recurring' for
// is_recurring=1 keep both paths through.
func TestWithdrawVoluntaryWFH_Succeeds(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	future := testutil.NextBusinessDay(time.Now().UTC().AddDate(0, 0, 5)).Format("2006-01-02")
	created, err := db.CreateWFHRequest(ctx, memberID, future)
	require.NoError(t, err)

	// CreateWFHRequest returns a pending row. Approve via raw
	// SQL so the gate sees an approved row in the gate test.
	_, err = db.ExecContext(ctx,
		`UPDATE wfh_requests SET status = 'approved', settled_at = ? WHERE id = ?`,
		time.Now().UTC(), created.ID)
	require.NoError(t, err)

	rows, err := db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "ad_hoc", rows[0].Origin)

	require.NoError(t, db.WithdrawOwnWFHRequest(ctx, rows[0].ID, memberID))
	row, err := db.GetWFHRequestByID(ctx, rows[0].ID)
	require.NoError(t, err)
	require.Equal(t, WFHStatusWithdrawn, row.Status)
}
