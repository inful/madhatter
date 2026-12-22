package wfh

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// futureWeekday returns the next occurrence of weekday strictly after from.
// If from is already weekday, returns from + 7 days.
func futureWeekday(from time.Time, weekday time.Weekday) time.Time {
	d := from.AddDate(0, 0, 1)
	for d.Weekday() != weekday {
		d = d.AddDate(0, 0, 1)
	}
	return d
}

// nextWeekdayInRange returns the next occurrence of weekday in the
// inclusive [start, end] range. Used by tests that need a future
// date (any date from today onward works, since withdrawal is now
// allowed up until midnight of the WFH day).
func nextWeekdayInRange(t *testing.T, start, end time.Time, weekday time.Weekday) time.Time {
	t.Helper()
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		if d.Weekday() == weekday {
			return d
		}
	}
	t.Fatalf("no %s in [%s, %s]", weekday, start.Format("2006-01-02"), end.Format("2006-01-02"))
	return time.Time{}
}

func TestEnsureRecurringMaterialized_FillsGaps(t *testing.T) {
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

	// Use a 14-day forward window so the test is independent of the
	// current day-of-week. The current period (7 days) may not contain a
	// future occurrence of Wed+Thu if the test runs late in the week.
	today := time.Now().UTC()
	start, end := today, today.AddDate(0, 0, 14)

	inserted, err := svc.EnsureRecurringMaterializedForMember(ctx, memberID, start, end)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, inserted, 1, "expected at least one future recurring occurrence to be materialized")

	rows, err := db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	for _, r := range rows {
		assert.Equal(t, database.WFHStatusApproved, r.Status)
		assert.True(t, r.IsRecurring, "materialized rows must carry is_recurring=1")
	}
}

func TestEnsureRecurringMaterialized_IsIdempotent(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, memberID, database.RecurringWFHDays{Thursday: true}))

	// Use a 14-day forward window so the test is independent of the
	// current day-of-week. A 7-day period may not contain a future
	// Thursday if the test runs late in the week.
	today := time.Now().UTC()
	start, end := today, today.AddDate(0, 0, 14)

	first, err := svc.EnsureRecurringMaterializedForMember(ctx, memberID, start, end)
	require.NoError(t, err)
	second, err := svc.EnsureRecurringMaterializedForMember(ctx, memberID, start, end)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, first, 1)
	assert.Equal(t, 0, second, "second call must not insert duplicates")
}

func TestEnsureRecurringMaterialized_SkipsPastDates(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, memberID, database.RecurringWFHDays{Monday: true}))

	// Range entirely in the past — materializer must insert 0 rows.
	pastStart := time.Now().UTC().AddDate(0, 0, -30)
	pastEnd := time.Now().UTC().AddDate(0, 0, -1)
	inserted, err := svc.EnsureRecurringMaterializedForMember(ctx, memberID, pastStart, pastEnd)
	require.NoError(t, err)
	assert.Equal(t, 0, inserted)
}

func TestEnsureRecurringMaterialized_SkipsMembersWithoutRecurring(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	// No SetTeamMemberRecurringWFHDays call.

	today := time.Now().UTC()
	start, end, err := svc.ComputePeriodBounds(today)
	require.NoError(t, err)

	inserted, err := svc.EnsureRecurringMaterializedForMember(ctx, memberID, start, end)
	require.NoError(t, err)
	assert.Equal(t, 0, inserted)
}

func TestEnsureRecurringMaterialized_PreservesWithdrawnRow(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, memberID, database.RecurringWFHDays{Thursday: true}))

	// Use a window starting from tomorrow and ending at the first
	// Thursday in that range. This guarantees the window contains
	// exactly one Thursday (the one we seed), so the materializer can't
	// insert a *second* one alongside the withdrawn row regardless of
	// what day-of-week the test runs on. (An earlier version of this
	// test used a fixed 8-day window, which silently contained two
	// Thursdays when today was Wednesday — a flaky-test bug.)
	today := time.Now().UTC()
	windowStart := today.AddDate(0, 0, 1)
	windowEnd := nextWeekdayInRange(t, windowStart, today.AddDate(0, 0, 8), time.Thursday)
	thursdayStr := windowEnd.Format("2006-01-02")
	now := time.Now().UTC()
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, memberID, thursdayStr, now))
	rows, err := db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	_, err = db.ExecContext(ctx, "UPDATE wfh_requests SET status = ?, withdrawn_at = ? WHERE id = ?",
		database.WFHStatusWithdrawn, now, rows[0].ID)
	require.NoError(t, err)

	// Materializer must not re-insert the withdrawn row.
	inserted, err := svc.EnsureRecurringMaterializedForMember(ctx, memberID, windowStart, windowEnd)
	require.NoError(t, err)
	assert.Equal(t, 0, inserted, "withdrawn row must suppress re-materialization")

	final, err := db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	require.Len(t, final, 1, "still exactly one row for Thursday")
	assert.Equal(t, database.WFHStatusWithdrawn, final[0].Status)
}

// TestEnsureRecurringMaterialized_TeamPathSkipsEveryExistingRow pins
// the skip rule on the path the settlement tick runs: the whole-team
// materializer.
//
// The team path is the one that runs every settlement tick, and the
// one whose existence check reads the window. A date the member
// already has a row for — whatever the row's status — is not
// materialized again, and a row that carries a time of day on the last
// day of the window counts as that day.
func TestEnsureRecurringMaterialized_TeamPathSkipsEveryExistingRow(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, aliceID, database.RecurringWFHDays{Thursday: true}))
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, bobID, database.RecurringWFHDays{Thursday: true}))

	today := time.Now().UTC()
	windowStart := today.AddDate(0, 0, 1)
	windowEnd := nextWeekdayInRange(t, windowStart, today.AddDate(0, 0, 8), time.Thursday)
	thursday := windowEnd.Format("2006-01-02")

	// Alice's row carries a time of day: it is still the Thursday of
	// the window, and the member's explicit state for that day.
	_, err = db.ExecContext(ctx,
		`INSERT INTO wfh_requests (id, member_id, date, status, is_recurring) VALUES (?, ?, ?, ?, 1)`,
		"team-alice", aliceID, thursday+"T09:00:00Z", database.WFHStatusDenied)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		`INSERT INTO wfh_requests (id, member_id, date, status, is_recurring) VALUES (?, ?, ?, ?, 1)`,
		"team-bob", bobID, thursday, database.WFHStatusCancelled)
	require.NoError(t, err)

	inserted, err := svc.EnsureRecurringMaterialized(ctx, windowStart, windowEnd)
	require.NoError(t, err)
	assert.Equal(t, 0, inserted, "a date that already has a row must not be materialized again")

	aliceRows, err := db.GetWFHRequestsByMember(ctx, aliceID)
	require.NoError(t, err)
	require.Len(t, aliceRows, 1)
	assert.Equal(t, database.WFHStatusDenied, aliceRows[0].Status)

	bobRows, err := db.GetWFHRequestsByMember(ctx, bobID)
	require.NoError(t, err)
	require.Len(t, bobRows, 1)
	assert.Equal(t, database.WFHStatusCancelled, bobRows[0].Status)
}

func TestEnsureRecurringMaterialized_AllMembers(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, aliceID, database.RecurringWFHDays{Wednesday: true}))
	// Bob has no recurring schedule.

	// Use a 14-day forward window so the test is independent of the
	// current day-of-week. The current period may not contain a future
	// Wednesday if the test runs late in the week.
	today := time.Now().UTC()
	start, end := today, today.AddDate(0, 0, 14)

	inserted, err := svc.EnsureRecurringMaterialized(ctx, start, end)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, inserted, 1, "Alice's Wed should be materialized")

	aliceRows, err := db.GetWFHRequestsByMember(ctx, aliceID)
	require.NoError(t, err)
	bobRows, err := db.GetWFHRequestsByMember(ctx, bobID)
	require.NoError(t, err)
	assert.NotEmpty(t, aliceRows)
	assert.Empty(t, bobRows, "Bob has no recurring schedule, must not be materialized")
}

// TestEnsureRecurringMaterialized_SkipsEveryExistingRow pins the
// skip rule: a date the member already has a row for — whatever the
// row's status — is not materialized again. The user's explicit
// state (a withdrawn recurring day, a pending request, a denial)
// survives the pass.
func TestEnsureRecurringMaterialized_SkipsEveryExistingRow(t *testing.T) {
	for _, status := range []string{
		database.WFHStatusApproved,
		database.WFHStatusPending,
		database.WFHStatusWithdrawn,
		database.WFHStatusDenied,
		database.WFHStatusCancelled,
	} {
		t.Run(status, func(t *testing.T) {
			ctx := context.Background()
			db, cleanup := setupWFHTestDB(t)
			defer cleanup()

			svc := NewService(db, testConfig())
			memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
			require.NoError(t, err)
			require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, memberID, database.RecurringWFHDays{Thursday: true}))

			today := time.Now().UTC()
			windowStart := today.AddDate(0, 0, 1)
			windowEnd := nextWeekdayInRange(t, windowStart, today.AddDate(0, 0, 8), time.Thursday)
			thursday := windowEnd.Format("2006-01-02")

			// The row is written directly: the ad-hoc request path
			// refuses a day the member's contract already covers.
			_, err = db.ExecContext(ctx,
				`INSERT INTO wfh_requests (id, member_id, date, status, is_recurring) VALUES (?, ?, ?, ?, 1)`,
				"existing-"+status, memberID, thursday, status)
			require.NoError(t, err)

			inserted, err := svc.EnsureRecurringMaterializedForMember(ctx, memberID, windowStart, windowEnd)
			require.NoError(t, err)
			assert.Equal(t, 0, inserted, "a date that already has a row must not be materialized again")

			rows, err := db.GetWFHRequestsByMember(ctx, memberID)
			require.NoError(t, err)
			require.Len(t, rows, 1, "the existing row must be the only one")
			assert.Equal(t, status, rows[0].Status, "the existing row keeps its status")
		})
	}
}

// TestEnsureRecurringMaterialized_SkipsTheRowTheMemberAlreadyHas
// pins the skip rule against the row the member already has for the
// date, whatever the row's stored timestamp says. The existence
// check used to compare the stored timestamp with the target date
// instant by instant, so a row carrying a time of day was invisible
// to it and the pass materialized a SECOND row for the same day.
func TestEnsureRecurringMaterialized_SkipsTheRowTheMemberAlreadyHas(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, memberID, database.RecurringWFHDays{Thursday: true}))

	today := time.Now().UTC()
	windowStart := today.AddDate(0, 0, 1)
	windowEnd := nextWeekdayInRange(t, windowStart, today.AddDate(0, 0, 8), time.Thursday)
	thursday := windowEnd.Format("2006-01-02")

	// The row carries a time of day — the date is still that Thursday.
	_, err = db.ExecContext(ctx,
		`INSERT INTO wfh_requests (id, member_id, date, status, is_recurring) VALUES (?, ?, ?, ?, 1)`,
		"existing-timestamped", memberID, thursday+"T09:00:00Z", database.WFHStatusWithdrawn)
	require.NoError(t, err)

	inserted, err := svc.EnsureRecurringMaterializedForMember(ctx, memberID, windowStart, windowEnd)
	require.NoError(t, err)
	assert.Equal(t, 0, inserted, "the member already has a row for that day")

	rows, err := db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	require.Len(t, rows, 1, "the pass must not add a second row for the same day")
	assert.Equal(t, database.WFHStatusWithdrawn, rows[0].Status)
}
