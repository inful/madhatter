package calendar

import (
	"strings"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestICalGenerator_EventsCarryDtStamp pins the RFC 5545 requirement.
//
// §3.6.1 lists "dtstamp / uid" under "The following are REQUIRED, but
// MUST NOT occur more than once", and §3.8.7.2 says the property
// "MUST be included in the VEVENT". Every generated event carried a
// UID and a LAST-MODIFIED but no DTSTAMP, and a strict importer
// rejects the feed.
func TestICalGenerator_EventsCarryDtStamp(t *testing.T) {
	generator := NewICalGenerator()
	require.NoError(t, generator.AddAssignment(database.RotaAssignment{
		ID:       "test-dtstamp",
		Date:     "2026-01-15",
		MemberID: "member-1",
	}, "John Doe"))

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	assert.Contains(t, icalStr, "DTSTAMP:", "every event must carry a DTSTAMP: %s", icalStr)
}

// TestICalGenerator_TimestampsAreStable pins that two fetches of the
// same rota carry the same timestamps.
//
// LAST-MODIFIED was the fetch time, so every event reported itself as
// modified on every poll: the clients re-imported (and re-notified)
// the whole rota every hour, for a rota that had not changed.
func TestICalGenerator_TimestampsAreStable(t *testing.T) {
	icalStr := buildOneDayCalendar(t)

	// The timestamps are the event's own day, not the moment the
	// feed was fetched.
	assert.Contains(t, icalStr, "LAST-MODIFIED:20260115T000000Z",
		"the timestamp must be the event's day, not the fetch time: %s", icalStr)
	assert.Contains(t, icalStr, "DTSTAMP:20260115T000000Z",
		"the timestamp must be the event's day, not the fetch time: %s", icalStr)
}

// TestICalGenerator_SignificantDateUIDIsStable pins the significant
// date's UID.
//
// The UID carried a per-generator counter, so it changed with the
// event's POSITION in the feed: a window that slid gave the same date
// a new UID, and the client saw a delete and a re-add — a duplicate
// event and a duplicate notification.
func TestICalGenerator_SignificantDateUIDIsStable(t *testing.T) {
	// A feed with two dates.
	withTwo := buildSignificantDateCalendar(t, "2026-12-22", "2026-12-23")
	uidsWithTwo := uidsOf(withTwo)
	require.Len(t, uidsWithTwo, 2)

	// The window slides: the first date ages out and the second one
	// is now first in the feed.
	withOne := buildSignificantDateCalendar(t, "2026-12-23")
	uidsWithOne := uidsOf(withOne)
	require.Len(t, uidsWithOne, 1)

	assert.Contains(t, uidsWithTwo, uidsWithOne[0],
		"the same significant date must keep its UID when the window slides")
}

// buildOneDayCalendar returns a serialized calendar with one rota
// assignment.
func buildOneDayCalendar(t *testing.T) string {
	t.Helper()
	generator := NewICalGenerator()
	require.NoError(t, generator.AddAssignment(database.RotaAssignment{
		ID:       "test-stable",
		Date:     "2026-01-15",
		MemberID: "member-1",
	}, "John Doe"))
	icalStr, err := generator.Serialize()
	require.NoError(t, err)
	return icalStr
}

// buildSignificantDateCalendar returns a serialized calendar with a
// significant date on each of the given days.
func buildSignificantDateCalendar(t *testing.T, days ...string) string {
	t.Helper()
	generator := NewICalGenerator()
	for _, day := range days {
		date, err := time.Parse("2006-01-02", day)
		require.NoError(t, err)
		require.NoError(t, generator.AddSignificantDate("item-1", "Leave deadline", "Propose your leave by then", date))
	}
	icalStr, err := generator.Serialize()
	require.NoError(t, err)
	return icalStr
}

// uidsOf returns the UID lines of a calendar.
func uidsOf(icalStr string) []string {
	var out []string
	for line := range strings.SplitSeq(icalStr, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "UID:") {
			out = append(out, line)
		}
	}
	return out
}
