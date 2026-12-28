package web

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBuildLeaveDayStates_SeesTheRowsOfTheDayOnly pins that the
// rule for who is at home still sees every row it needs when the
// views hand it the day's rows instead of the whole range.
//
// The leave views rebuild the day's presence for every working day of
// the twelve-month horizon, and the rule was handed every WFH row of
// the range and picked the day's out of them: the cost was the days
// times the rows of the whole year. The rows are indexed by day now.
//
// The rows that are NOT approved matter as much as the approved ones:
// an explicit decision (a withdrawal, a denial) is what tells the
// rule that a member comes in.
func TestBuildLeaveDayStates_SeesTheRowsOfTheDayOnly(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	alice := addGuidanceMember(t, db, "Alice")
	bob := addGuidanceMember(t, db, "Bob")
	carol := addGuidanceMember(t, db, "Carol")

	// Both are contractually at home on that weekday, and the
	// materialiser wrote the approved row for it.
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, alice, contractualDaysFor(guidanceDay)))
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, bob, contractualDaysFor(guidanceDay)))
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, alice, guidanceDay, time.Now().UTC()))
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, bob, guidanceDay, time.Now().UTC()))

	// Bob withdraws his: the explicit decision means he comes in,
	// whatever his contract says.
	bobRows, err := db.GetWFHRequestsByMember(ctx, bob)
	require.NoError(t, err)
	require.Len(t, bobRows, 1)
	require.NoError(t, db.WithdrawOwnWFHRequest(ctx, bobRows[0].ID, bob))

	inputs, err := h.loadPlanningInputs(ctx, time.Now().UTC().AddDate(0, 0, -1), time.Now().UTC().AddDate(0, 0, 7))
	require.NoError(t, err)

	day := buildLeaveDayStates(inputs, guidanceDay)

	// Alice is at home on her contractual day.
	assert.Equal(t, PlanningStateWFH, day.states[alice].State,
		"a contractual WFH day puts the member at home")
	// Bob comes in: his row was withdrawn.
	assert.Equal(t, PlanningStateOnSite, day.states[bob].State,
		"a withdrawn WFH request means the member comes in")
	// Carol is in the office.
	assert.Equal(t, PlanningStateOnSite, day.states[carol].State)
}

// TestPlanningInputs_IndexesEveryRow pins that the index holds every
// row of the range, not only the approved ones: the rule reads the
// rows that are NOT approved too.
func TestPlanningInputs_IndexesEveryRow(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	alice := addGuidanceMember(t, db, "Alice")
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, alice, contractualDaysFor(guidanceDay)))
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, alice, guidanceDay, time.Now().UTC()))

	rows, err := db.GetWFHRequestsByMember(ctx, alice)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NoError(t, db.WithdrawOwnWFHRequest(ctx, rows[0].ID, alice))

	inputs, err := h.loadPlanningInputs(ctx, time.Now().UTC().AddDate(0, 0, -1), time.Now().UTC().AddDate(0, 0, 7))
	require.NoError(t, err)

	require.Len(t, inputs.wfhByDate[guidanceDay], 1,
		"the withdrawn row must be indexed too: it is what tells the rule the member comes in")
	require.Len(t, inputs.wfh, 1)
	assert.Equal(t, database.WFHStatusWithdrawn, inputs.wfhByDate[guidanceDay][0].Status)
}

// contractualDaysFor returns the recurring WFH days that cover the
// weekday of the given date.
func contractualDaysFor(dateStr string) database.RecurringWFHDays {
	date, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		return database.RecurringWFHDays{}
	}
	days := database.RecurringWFHDays{}
	switch date.Weekday() {
	case time.Monday:
		days.Monday = true
	case time.Tuesday:
		days.Tuesday = true
	case time.Wednesday:
		days.Wednesday = true
	case time.Thursday:
		days.Thursday = true
	case time.Friday:
		days.Friday = true
	case time.Saturday, time.Sunday:
		// The weekend is never a contractual WFH day.
	}
	return days
}
