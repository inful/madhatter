package web

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/require"
)

// TestBuildGuidance_AContractualWFHDayIsNotOnSite pins that a
// member whose contractual weekday covers the day is at home, even
// when the materialiser has not written the row yet.
//
// The guidance used to count only the rows that existed, so a member
// with a contracted Wednesday was counted as being in the office —
// the on-site count was one too high and the day read "above floor"
// when it was not. The dashboard has always projected the
// contractual day; the guidance now agrees with it.
func TestBuildGuidance_AContractualWFHDayIsNotOnSite(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	alice := addGuidanceMember(t, db, "Alice")
	addGuidanceMember(t, db, "Bob")
	carol := addGuidanceMember(t, db, "Carol")
	addGuidanceMember(t, db, "Dave")

	// Alice is contractually at home on the guidance day. No row
	// exists: the materialiser has not reached the day.
	day, err := time.Parse("2006-01-02", guidanceDay)
	require.NoError(t, err)
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, alice, database.RecurringWFHDays{
		Wednesday: day.Weekday() == time.Wednesday,
		Tuesday:   day.Weekday() == time.Tuesday,
		Thursday:  day.Weekday() == time.Thursday,
		Monday:    day.Weekday() == time.Monday,
		Friday:    day.Weekday() == time.Friday,
	}))

	days, err := h.buildGuidance(ctx, GuidanceInput{
		MemberID:  carol,
		StartDate: guidanceDay,
		EndDate:   guidanceDay,
	})
	require.NoError(t, err)
	require.Len(t, days, 1)

	// Bob, Carol and Dave are on site; Alice is at home.
	require.Equal(t, 3, days[0].OnSite,
		"a member whose contractual day covers the date is at home, whether or not the row exists")
	require.Equal(t, 2, days[0].OnSiteAfter,
		"Carol would be away if her request were approved")
}
