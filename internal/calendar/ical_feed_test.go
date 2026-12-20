package calendar

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/dates"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nextWeekday returns the given day moved forward to the next weekday.
// The holiday tests need a working day: a holiday on a weekend carries
// no duty, so the feed skips it.
func nextWeekday(from time.Time) time.Time {
	day := from
	for dates.IsWeekend(day) {
		day = day.AddDate(0, 0, 1)
	}
	return day
}

// nextSaturday returns the next Saturday on or after the given day.
func nextSaturday(from time.Time) time.Time {
	day := from
	for day.Weekday() != time.Saturday {
		day = day.AddDate(0, 0, 1)
	}
	return day
}

// TestGenerateICalForTokenWithOptions_IncludesHolidayEvents pins the
// holiday events on the member's own feed. The rota skips holidays, so
// a public holiday has no duty row and the member's feed was simply
// empty for that day — even though the operator's HOLIDAY_TEMPLATE_*
// env vars promised the holiday on the calendar.
func TestGenerateICalForTokenWithOptions_IncludesHolidayEvents(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	holidayDate := nextWeekday(time.Now().UTC().AddDate(0, 0, 3))
	lookup := &stubHolidayLookup{holidays: map[string]string{
		holidayDate.Format("2006-01-02"): "Constitution Day",
	}}

	icsStr, err := GenerateICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{
		HolidayLookup: lookup,
	})
	require.NoError(t, err)

	assert.Contains(t, icsStr, "SUMMARY:Office Closed - Constitution Day",
		"a holiday in the window must appear on the member's own feed")
	assert.Contains(t, icsStr, "DTSTART;VALUE=DATE:"+holidayDate.Format("20060102"),
		"the holiday event must sit on the day the holiday falls")
}

// TestGenerateOthersICalForTokenWithOptions_SkipsWeekendHolidays pins
// that a holiday on a Saturday or a Sunday does not become an all-day
// "Office Closed" event: the office was shut anyway and the weekend
// carries no duty.
func TestGenerateOthersICalForTokenWithOptions_SkipsWeekendHolidays(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	saturday := nextSaturday(time.Now().UTC().AddDate(0, 0, 1))
	lookup := &stubHolidayLookup{holidays: map[string]string{
		saturday.Format("2006-01-02"): "Saturday Holiday",
	}}

	icsStr, err := GenerateOthersICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{
		HolidayLookup: lookup,
	})
	require.NoError(t, err)

	assert.NotContains(t, icsStr, "Office Closed - Saturday Holiday",
		"a holiday on a weekend must not become an all-day event")
}

// TestGenerateOthersICalForTokenWithOptions_WindowIsUTC pins the team
// feed's window to UTC, the window the member feed uses. The team feed
// computed its window in the server's local time, so on a host east of
// UTC the team feed started a day later than the member feed:
// team.ics dropped today's duty while ics kept it.
func TestGenerateOthersICalForTokenWithOptions_WindowIsUTC(t *testing.T) {
	// Move the process's local time zone a day ahead of UTC, so the
	// local date and the UTC date differ no matter what time it is.
	utcNow := time.Now().UTC()
	originalLocal := time.Local
	t.Cleanup(func() { time.Local = originalLocal })
	offsetSeconds := int(time.Duration(24-utcNow.Hour()) * time.Hour / time.Second)
	time.Local = time.FixedZone("UTC+1day", offsetSeconds)

	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	utcToday := utcNow.Format("2006-01-02")
	_, err = db.CreateRotaAssignment(ctx, utcToday, bobID, false, nil)
	require.NoError(t, err)

	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	icsStr, err := GenerateOthersICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{})
	require.NoError(t, err)

	assert.Contains(t, icsStr, "DTSTART;VALUE=DATE:"+utcNow.Format("20060102"),
		"the team feed's window must start on the UTC day, like the member feed's")
}
