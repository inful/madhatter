package api

import (
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPresenceLists_MemberIsInOneBucketOnly pins that a member is in
// exactly one presence list.
//
// The API listed a member per RECORD: someone who was on leave and
// also had an approved WFH row for the same day came back in the
// "away" list AND in the "WFH" list, and out of "present" — so the
// headcount did not add up. The calendar feed puts the same member in
// the leave list only: one bucket per member, leave first.
func TestPresenceLists_MemberIsInOneBucketOnly(t *testing.T) {
	member := database.TeamMember{ID: "m1", Name: "Alice"}
	memberMap := map[string]database.TeamMember{"m1": member}

	day := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
	leaves := []database.LeaveRecord{{ID: "l1", MemberID: "m1", StartDate: day, EndDate: day}}
	wfhs := []database.WFHRequest{{ID: "w1", MemberID: "m1", Date: day.Format("2006-01-02")}}

	present, away, wfh := buildPresenceListsWithWFH(memberMap, leaves, wfhs, day)

	assert.Empty(t, present, "a member who is away is not on site")
	require.Len(t, away, 1, "the member is on leave")
	require.Empty(t, wfh, "the member is on leave, not at home")
	assert.Equal(t, "Alice", away[0].Name)
}

// TestPresenceLists_RecurringWFHIsNotOnSite pins that a member whose
// contractual day is today is at home, not on site.
func TestPresenceLists_RecurringWFHIsNotOnSite(t *testing.T) {
	member := database.TeamMember{ID: "m1", Name: "Alice", RecurringWFHMonday: true}
	memberMap := map[string]database.TeamMember{"m1": member}

	day := time.Date(2026, 1, 19, 0, 0, 0, 0, time.UTC) // a Monday
	require.Equal(t, time.Monday, day.Weekday())

	present, away, wfh := buildPresenceListsWithWFH(memberMap, nil, nil, day)

	assert.Empty(t, present)
	assert.Empty(t, away)
	require.Len(t, wfh, 1)
	assert.Equal(t, "Alice", wfh[0].Name)
}
