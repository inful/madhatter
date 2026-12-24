package api

import (
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mustDate parses a date for the fixtures.
func mustDate(t *testing.T, dateStr string) time.Time {
	t.Helper()
	d, err := time.Parse("2006-01-02", dateStr)
	require.NoError(t, err)
	return d
}

// TestPresenceLists_MemberIsInOneBucketOnly pins that a member is in
// exactly one presence list.
//
// The API listed a member per RECORD: someone who was on leave and
// also had an approved WFH row for the same day came back in the
// "away" list AND in the "WFH" list, and out of "present" — so the
// headcount did not add up. The calendar feed puts the same member in
// the leave list only: one bucket per member, leave first.
func TestPresenceLists_MemberIsInOneBucketOnly(t *testing.T) {
	members := []database.TeamMember{{ID: "m1", Name: "Alice"}}

	leaves := []database.LeaveRecord{{ID: "l1", MemberID: "m1", StartDate: mustDate(t, "2026-01-15"), EndDate: mustDate(t, "2026-01-15")}}
	wfhs := []database.WFHRequest{{ID: "w1", MemberID: "m1", Date: "2026-01-15", Status: database.WFHStatusApproved}}

	present, away, wfh := buildPresenceListsWithWFH(members, leaves, wfhs, "2026-01-15")

	assert.Empty(t, present, "a member who is away is not on site")
	require.Len(t, away, 1, "the member is on leave")
	require.Empty(t, wfh, "the member is on leave, not at home")
	assert.Equal(t, "Alice", away[0].Name)
}

// TestPresenceLists_RecurringWFHIsNotOnSite pins that a member whose
// contractual day is today is at home, not on site.
func TestPresenceLists_RecurringWFHIsNotOnSite(t *testing.T) {
	members := []database.TeamMember{{ID: "m1", Name: "Alice", RecurringWFHMonday: true}}

	present, away, wfh := buildPresenceListsWithWFH(members, nil, nil, "2026-01-19")

	assert.Empty(t, present)
	assert.Empty(t, away)
	require.Len(t, wfh, 1)
	assert.Equal(t, "Alice", wfh[0].Name)
}

// TestPresenceLists_AWithdrawnRecurringDayIsOnSite pins that a member
// who withdrew their recurring day is reported as on site.
//
// The dashboard has had that rule since the withdrawal bug was fixed
// there: an explicit decision for a day wins over the contractual
// weekday. The API kept its own copy of the presence rule and never
// got the rule — it fetched the approved rows only, so the withdrawal
// was invisible and the member was reported as working from home while
// the dashboard reported them on site.
func TestPresenceLists_AWithdrawnRecurringDayIsOnSite(t *testing.T) {
	members := []database.TeamMember{{ID: "m1", Name: "Alice", RecurringWFHMonday: true}}
	wfhs := []database.WFHRequest{{ID: "w1", MemberID: "m1", Date: "2026-01-19", Status: database.WFHStatusWithdrawn}}

	present, away, wfh := buildPresenceListsWithWFH(members, nil, wfhs, "2026-01-19")

	require.Len(t, present, 1, "a member who withdrew their recurring day is coming in")
	assert.Equal(t, "Alice", present[0].Name)
	assert.Empty(t, away)
	assert.Empty(t, wfh, "the withdrawn day must not be reported as working from home")
}
