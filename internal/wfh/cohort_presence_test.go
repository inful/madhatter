package wfh

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nextWeekday returns the next date (UTC, from tomorrow) that falls
// on the given weekday. The cohort tests need a date whose weekday
// matches a member's contractual recurring day.
func nextWeekday(t *testing.T, weekday time.Weekday) string {
	t.Helper()
	d := time.Now().UTC().AddDate(0, 0, 1)
	for range 7 {
		if d.Weekday() == weekday {
			return d.Format("2006-01-02")
		}
		d = d.AddDate(0, 0, 1)
	}
	t.Fatalf("no %s within a week", weekday)
	return ""
}

// TestNewCohort_ContractualDayIsAwayWithoutAMaterialisedRow pins
// that the cohort answers "who is at home" with the shared rule
// (database.AtHomeMemberIDs), like the dashboard, the API, the leave
// guidance and the calendar feed.
//
// The cohort used to count only the rows that exist. A member whose
// contracted weekday the materialiser had not written yet was counted
// as being in the office, so the seat cap sent one person too many
// home and the office sat one seat short.
func TestNewCohort_ContractualDayIsAwayWithoutAMaterialisedRow(t *testing.T) {
	ctx := context.Background()
	svc, db, cleanup := cohortTestService(t)
	defer cleanup()

	alice := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	contractual := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, contractual, database.RecurringWFHDays{
		Monday: true,
	}))

	date := nextWeekday(t, time.Monday)

	c, err := svc.NewCohort(ctx, date)
	require.NoError(t, err)

	assert.NotContains(t, c.AtHome, alice, "a member with no WFH row is not at home")
	assert.Contains(t, c.AtHome, contractual,
		"a contractual weekday is at home whether or not the row exists yet")
	assert.Len(t, c.OnSite(), 1, "the member who is at home is not in the office")
	assert.Equal(t, 1, c.PoolAway(), "the member who is at home is away from the pool")
	assert.NotContains(t, memberIDs(c.Candidates()), contractual,
		"a member who is already at home cannot be picked — it frees no seat")
}

// TestNewCohort_ContractualDayWithAWithdrawnRowIsOnSite pins the
// other half of the shared rule: an explicit decision for the date
// (here a withdrawal) wins over the contractual day, so the member is
// coming in and counts as on-site.
func TestNewCohort_ContractualDayWithAWithdrawnRowIsOnSite(t *testing.T) {
	ctx := context.Background()
	svc, db, cleanup := cohortTestService(t)
	defer cleanup()

	seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	contractual := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, contractual, database.RecurringWFHDays{
		Monday: true,
	}))

	date := nextWeekday(t, time.Monday)
	// The recurring row the materialiser writes, then withdrawn by
	// the member: their explicit decision for the day.
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, contractual, date, time.Now().UTC()))
	row, err := db.GetWFHRequestByMemberAndDate(ctx, contractual, date)
	require.NoError(t, err)
	require.NoError(t, db.WithdrawWFHRequest(ctx, row.ID, ""))

	c, err := svc.NewCohort(ctx, date)
	require.NoError(t, err)

	assert.NotContains(t, c.AtHome, contractual,
		"a withdrawn day beats the contractual day")
	assert.Len(t, c.OnSite(), 2, "the member who withdrew the day is on-site")
}

// TestAssignWFHForDate_ContractualMemberWithoutARowIsNotPicked pins
// the seat cap's arithmetic: a member who is at home on their
// contractual day (the materialiser has not written the row yet) is
// not in the office, so the picker must not count them as on-site —
// and must not pick them, since sending them home frees no seat.
//
// Four members, one of them at home: three on-site, a cap of two
// means exactly one person is sent home.
func TestAssignWFHForDate_ContractualMemberWithoutARowIsNotPicked(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	cfg := pickerTestConfig()
	cfg.SeatCap = 2
	svc := NewService(db, cfg)

	seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	contractual := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
	seedPickerMember(t, ctx, db, "Carol", "carol@example.com")
	seedPickerMember(t, ctx, db, "Dave", "dave@example.com")
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, contractual, database.RecurringWFHDays{
		Monday: true,
	}))

	date := nextWeekday(t, time.Monday)
	require.False(t, svc.IsHoliday(date), "the test date must be a working day")
	require.NoError(t, svc.AssignWFHForDate(ctx, date))

	rows, err := db.GetWFHRequestsByDate(ctx, date)
	require.NoError(t, err)

	require.Len(t, rows, 1, "three on-site with a cap of two means one person is sent home")
	assert.NotEqual(t, contractual, rows[0].MemberID,
		"the member who is already at home must not be the one sent home")
}
