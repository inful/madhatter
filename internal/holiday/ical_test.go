package holiday

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestParseICalContent_PlainEvent pins the ordinary case: one
// all-day event is one holiday.
func TestParseICalContent_PlainEvent(t *testing.T) {
	content := `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Test//EN
BEGIN:VEVENT
SUMMARY:Christmas Day
DTSTART;VALUE=DATE:20261225
END:VEVENT
END:VCALENDAR`

	holidays, err := ParseICalContent(content)
	require.NoError(t, err)
	require.Len(t, holidays, 1)
	assert.Equal(t, "2026-12-25", holidays[0].Date)
	assert.Equal(t, "Christmas Day", holidays[0].Name)
}

// TestParseICalContent_TruncatedFeedIsRefused pins that a calendar
// cut off mid-file is an error, not a shorter list.
//
// The caller REPLACES the feed's set with what the parser returns, so
// a truncated feed would silently drop every holiday it did not
// carry — and the rota would hand out duty on them.
func TestParseICalContent_TruncatedFeedIsRefused(t *testing.T) {
	content := `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Test//EN
BEGIN:VEVENT
SUMMARY:Christmas Day
DTSTART;VALUE=DATE:20261225
END:VEVENT
BEGIN:VEVENT
SUMMARY:Boxing Day
DTSTART;VALUE=DATE:20261226
END:VEVENT`

	_, err := ParseICalContent(content)
	require.Error(t, err, "a truncated calendar must be refused")
	assert.Contains(t, err.Error(), "truncated")
}

// TestParseICalContent_MultiDayEvent pins that a closure spanning
// several days is one holiday per day.
//
// DTEND is the day AFTER the last day (iCalendar's dates are
// exclusive), so an event from the 24th to the 27th closes four
// days: the 24th, 25th, 26th and 27th.
func TestParseICalContent_MultiDayEvent(t *testing.T) {
	content := `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Test//EN
BEGIN:VEVENT
SUMMARY:Christmas closure
DTSTART;VALUE=DATE:20261224
DTEND;VALUE=DATE:20261228
END:VEVENT
END:VCALENDAR`

	holidays, err := ParseICalContent(content)
	require.NoError(t, err)
	require.Len(t, holidays, 4, "every day of the closure is a holiday")

	dates := make([]string, 0, len(holidays))
	for _, h := range holidays {
		dates = append(dates, h.Date)
	}
	assert.Equal(t, []string{"2026-12-24", "2026-12-25", "2026-12-26", "2026-12-27"}, dates)
}

// TestParseICalContent_YearlyEvent pins that a yearly holiday is a
// holiday in every year the rota reads.
//
// The rota looks a year ahead, so a feed that writes New Year's Day
// once with a yearly rule must still carry next year's date —
// otherwise the rota hands out duty on it.
func TestParseICalContent_YearlyEvent(t *testing.T) {
	content := `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Test//EN
BEGIN:VEVENT
SUMMARY:New Year's Day
DTSTART;VALUE=DATE:20260101
RRULE:FREQ=YEARLY
END:VEVENT
END:VCALENDAR`

	holidays, err := ParseICalContent(content)
	require.NoError(t, err)
	require.NotEmpty(t, holidays)

	years := make(map[int]bool, len(holidays))
	for _, h := range holidays {
		day, parseErr := time.Parse("2006-01-02", h.Date)
		require.NoError(t, parseErr)
		assert.Equal(t, "01-01", day.Format("01-02"), "the holiday keeps its month-day")
		years[day.Year()] = true
	}
	assert.GreaterOrEqual(t, len(years), 2,
		"a yearly holiday must cover more than the year it was written in")
}

// TestParseICalContent_EmptyCalendarIsNotAFailure pins that a
// provider that lists no holidays is an empty set, not an error.
//
// Treating it as a failure kept the stale set alive and reported the
// same "error" every minute.
func TestParseICalContent_EmptyCalendarIsNotAFailure(t *testing.T) {
	content := `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Test//EN
END:VCALENDAR`

	holidays, err := ParseICalContent(content)
	require.NoError(t, err, "an empty calendar is not a failure")
	assert.Empty(t, holidays)
}
