package wfh

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/dates"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestScoreCandidates_CountsThePeriodOfTheDayItPicks pins that the
// picker ranks by the quota period of the day it is picking.
//
// The settlement runs the picker for every day of its window, and
// with a 7-day period roughly half of those days belong to the NEXT
// one. The ranking counted the days each candidate had used in the
// period TODAY falls in, so for the days in the next period the
// picker chose by the wrong number — and the settlement, which
// decides the same question, counted the right one.
func TestScoreCandidates_CountsThePeriodOfTheDayItPicks(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	cfg := pickerTestConfig()
	svc := NewService(db, cfg)

	aliceID := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	bobID := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")

	// A weekday in one period and a weekday in the period after it.
	// Both are worked out from the service's own bounds and are in
	// the future, so the test does not depend on the calendar.
	tomorrow := time.Now().UTC().AddDate(0, 0, 1)
	periodAStart, periodAEnd, err := svc.ComputePeriodBounds(tomorrow.AddDate(0, 0, 7))
	require.NoError(t, err)
	periodBStart, periodBEnd, err := svc.ComputePeriodBounds(tomorrow.AddDate(0, 0, 14))
	require.NoError(t, err)
	require.NotEqual(t, periodAStart, periodBStart, "the two dates must fall in different periods")

	currentDate := firstWeekdayIn(t, maxTime(periodAStart, tomorrow), periodAEnd)
	nextDate := firstWeekdayIn(t, maxTime(periodBStart, tomorrow), periodBEnd)

	aliceReq, err := db.CreateWFHRequest(ctx, aliceID, currentDate.Format("2006-01-02"))
	require.NoError(t, err)
	require.NoError(t, db.UpdateWFHRequestStatus(ctx, aliceReq.ID, database.WFHStatusApproved))

	bobReq, err := db.CreateWFHRequest(ctx, bobID, nextDate.Format("2006-01-02"))
	require.NoError(t, err)
	require.NoError(t, db.UpdateWFHRequestStatus(ctx, bobReq.ID, database.WFHStatusApproved))

	candidates := []database.TeamMember{
		{ID: aliceID, Name: "Alice"},
		{ID: bobID, Name: "Bob"},
	}

	t.Run("the day in the next period", func(t *testing.T) {
		cohort, cohortErr := svc.NewCohort(ctx, nextDate.Format("2006-01-02"))
		require.NoError(t, cohortErr)

		scored, scoreErr := svc.scoreCandidates(ctx, candidates, cohort, nextDate)
		require.NoError(t, scoreErr)

		counts := map[string]int{}
		for i := range scored {
			counts[scored[i].m.ID] = scored[i].periodWFHCount
		}
		assert.Equal(t, 0, counts[aliceID],
			"Alice's WFH day is in the current period, so it does not count against the next one")
		assert.Equal(t, 1, counts[bobID],
			"Bob's WFH day is in the period of the day being picked")
	})

	t.Run("the day in the current period", func(t *testing.T) {
		cohort, cohortErr := svc.NewCohort(ctx, currentDate.Format("2006-01-02"))
		require.NoError(t, cohortErr)

		scored, scoreErr := svc.scoreCandidates(ctx, candidates, cohort, currentDate)
		require.NoError(t, scoreErr)

		counts := map[string]int{}
		for i := range scored {
			counts[scored[i].m.ID] = scored[i].periodWFHCount
		}
		assert.Equal(t, 1, counts[aliceID],
			"Alice's WFH day is in the period of the day being picked")
		assert.Equal(t, 0, counts[bobID],
			"Bob's WFH day is in the next period, so it does not count against this one")
	})
}

// firstWeekdayIn returns the first weekday in [from, to].
func firstWeekdayIn(t *testing.T, from, to time.Time) time.Time {
	t.Helper()
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		if !dates.IsWeekend(d) {
			return d
		}
	}
	t.Fatalf("no weekday between %s and %s", from.Format("2006-01-02"), to.Format("2006-01-02"))
	return time.Time{}
}

// maxTime returns the later of the two instants.
func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
