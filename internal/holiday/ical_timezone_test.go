package holiday

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestParseICalContent_ATimedEventIsDatedInUTC pins that a holiday
// with a time of day lands on the UTC day.
//
// The app's day is the UTC day: the rota, the WFH rules and the
// database's own date('now') all work in UTC. The parser took the
// date part of the value as it stood, so a feed that lists a timed
// event at 00:30 in UTC+1 — which is 23:30 on the day before in UTC
// — put the holiday on the wrong day: the office was treated as open
// on the day it was closed.
func TestParseICalContent_ATimedEventIsDatedInUTC(t *testing.T) {
	content := `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Test//EN
BEGIN:VEVENT
SUMMARY:Office closed
DTSTART:20261224T003000+0100
END:VEVENT
END:VCALENDAR`

	holidays, err := ParseICalContent(content)
	require.NoError(t, err)
	require.Len(t, holidays, 1)
	assert.Equal(t, "2026-12-23", holidays[0].Date,
		"00:30 on the 24th in UTC+1 is 23:30 on the 23rd in UTC")
}

// TestParseICalContent_ATimedEventInUTCIsUnchanged pins that a timed
// event already in UTC keeps its day.
func TestParseICalContent_ATimedEventInUTCIsUnchanged(t *testing.T) {
	content := `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Test//EN
BEGIN:VEVENT
SUMMARY:Office closed
DTSTART:20261224T003000Z
END:VEVENT
END:VCALENDAR`

	holidays, err := ParseICalContent(content)
	require.NoError(t, err)
	require.Len(t, holidays, 1)
	assert.Equal(t, "2026-12-24", holidays[0].Date)
}
