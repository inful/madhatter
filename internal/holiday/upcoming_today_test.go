package holiday

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGetUpcomingHolidays_IncludesToday pins that today's holiday is
// listed as upcoming.
//
// The holiday's date is midnight UTC, which is before any "now" on
// that day, so the comparison dropped the holiday the team is
// standing in: the API answered "Found 0 upcoming holidays" on
// Christmas Day, and the comment above the code claimed the UTC
// switch had fixed exactly this.
func TestGetUpcomingHolidays_IncludesToday(t *testing.T) {
	store := NewStore()
	today := time.Now().UTC().Format("2006-01-02")
	store.UpdateFeed("https://example.com/holidays.ics", []Holiday{
		{Date: today, Name: "Christmas Day"},
	})

	got := store.GetUpcomingHolidays(7)
	require.Len(t, got, 1, "today's holiday must be listed as upcoming")
	assert.Equal(t, "Christmas Day", got[0].Name)
}
