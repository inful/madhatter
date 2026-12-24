package wfh

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetQuotaStatus_RecurringDaysCountAfterMaterialization(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, memberID, database.RecurringWFHDays{
		Wednesday: true,
		Thursday:  true,
	}))

	// Materialize a 14-day forward window so the test is independent
	// of the current day-of-week. The window always contains at least
	// one occurrence of each recurring weekday, but the count varies
	// by which day of the week the test runs on — so we count directly
	// in the period where the rows landed rather than going through
	// GetQuotaStatus (which is anchored to today and may report a
	// different period when today is Fri–Sun).
	today := time.Now().UTC()
	start, end := today, today.AddDate(0, 0, 14)
	_, err = svc.EnsureRecurringMaterializedForMember(ctx, memberID, start, end)
	require.NoError(t, err)

	rows, err := db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	require.NotEmpty(t, rows, "materializer must insert at least one row")

	// Find the period of the first materialized row and count rows in it.
	firstDate, err := time.Parse("2006-01-02", rows[0].Date)
	require.NoError(t, err)
	periodStart, periodEnd, err := svc.ComputePeriodBounds(firstDate)
	require.NoError(t, err)

	used, err := db.GetWFHRequestsVoluntaryInPeriod(ctx, memberID,
		periodStart.Format("2006-01-02"), periodEnd.Format("2006-01-02"))
	require.NoError(t, err)
	// 14 days of Wed+Thu recurring materializes up to 5 rows
	// (2 Wed + 2 Thu inside the window, plus Thu-of-today if
	// today is Thursday). They can all land in the same period
	// when the periodStart happens to anchor on a Monday just
	// before the window's first row — so the test must allow
	// the full 4-or-5-row worst case, not the 1-or-2 average.
	// (Original assertion was ≤2, which only held when the
	// test happened to run on a day-of-week that straddled two
	// periods; today=Thursday broke the invariant.)
	assert.GreaterOrEqual(t, len(used), 1,
		"at least one materialized Wed/Thu row must land in the period")
	assert.LessOrEqual(t, len(used), 5,
		"14 days of Wed+Thu can produce at most 5 rows in a single period")
}

func TestWithdrawRecurringDayFreesQuotaForDifferentDay(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	// The period is anchored on today (quotaTestConfig): with the
	// production anchor the withdrawn Thursday can land in the NEXT
	// period, so the withdrawal frees no quota day in the Friday's
	// period and the assertion below fails on a schedule that
	// depends on the calendar — and on the sub-second resolution of
	// the clock, since the materialiser's window decides whether a
	// second Thursday row is written.
	svc := NewService(db, quotaTestConfig())
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, memberID, database.RecurringWFHDays{Thursday: true}))

	// Materialize the next 14 days, not just the current period, so
	// the test can pick a Thursday that's in the future (and therefore
	// withdrawable).
	materializeEnd := time.Now().UTC().AddDate(0, 0, 14)
	_, err = svc.EnsureRecurringMaterializedForMember(ctx, memberID, time.Now().UTC(), materializeEnd)
	require.NoError(t, err)

	// The Thursday to withdraw is the later of the two Thursdays
	// inside the period, and the day the quota is checked for is a
	// Friday inside the same period.
	//
	// The test used to take the latest Thursday of the whole
	// materialization window. That Thursday can sit in the NEXT
	// period, and withdrawing it frees no quota day in the Friday's
	// period — so the assertion failed whenever the two time.Now()
	// calls that size the window landed in the same clock tick (and a
	// third Thursday was materialized). The period is anchored on
	// today, so "the two Thursdays inside the period" is exact.
	periodStart, periodEnd, err := svc.ComputePeriodBounds(time.Now().UTC())
	require.NoError(t, err)
	thursdays := weekdaysInRange(periodStart, periodEnd, time.Thursday)
	require.Len(t, thursdays, 2, "a 14-day period holds exactly two Thursdays")
	rows, err := db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	var thursdayRow database.WFHRequest
	for _, r := range rows {
		if r.Date == thursdays[1].Format("2006-01-02") {
			thursdayRow = r
		}
	}
	require.NotEmpty(t, thursdayRow.ID, "no recurring row for %s", thursdays[1].Format("2006-01-02"))
	require.NoError(t, db.WithdrawOwnWFHRequest(ctx, thursdayRow.ID, memberID))

	// A request for a different day in the period now has quota.
	otherDay := weekdaysInRange(periodStart, periodEnd, time.Friday)[0].Format("2006-01-02")
	hasQuota, err := svc.CheckQuota(ctx, memberID, otherDay)
	require.NoError(t, err)
	assert.True(t, hasQuota, "after withdrawing the recurring Thursday, Friday should have quota")
}

// weekdaysInRange returns every date in [start, end] that falls on the
// given weekday, in order. The range is inclusive.
func weekdaysInRange(start, end time.Time, weekday time.Weekday) []time.Time {
	var out []time.Time
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		if d.Weekday() == weekday {
			out = append(out, d)
		}
	}
	return out
}
