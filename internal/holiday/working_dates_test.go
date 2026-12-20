package holiday

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestParseWorkingDates_MonthDayEntry pins the recurring form: an
// MM-DD entry names that day in every year.
func TestParseWorkingDates_MonthDayEntry(t *testing.T) {
	w := ParseWorkingDates("12-24")

	require.Equal(t, 1, w.Len())
	assert.True(t, w.Contains(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)))
	assert.True(t, w.Contains(time.Date(2027, 12, 24, 0, 0, 0, 0, time.UTC)),
		"an MM-DD entry applies to that day in every year")
	assert.False(t, w.Contains(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)))
	assert.Equal(t, "12-24", w.String())
}

// TestParseWorkingDates_UnpaddedEntry pins that the month and the day
// may be written without a leading zero. An entry the operator's
// editor silently dropped would be a working day that stays a
// holiday — the exact failure this list exists to prevent.
func TestParseWorkingDates_UnpaddedEntry(t *testing.T) {
	w := ParseWorkingDates("1-2")

	require.Equal(t, 1, w.Len())
	assert.True(t, w.Contains(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)))
	assert.False(t, w.Contains(time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)))
}

// TestParseWorkingDates_ExactEntry pins the one-off form: a
// YYYY-MM-DD entry names that date only.
func TestParseWorkingDates_ExactEntry(t *testing.T) {
	w := ParseWorkingDates("2026-12-24")

	require.Equal(t, 1, w.Len())
	assert.True(t, w.Contains(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)))
	assert.False(t, w.Contains(time.Date(2027, 12, 24, 0, 0, 0, 0, time.UTC)),
		"an exact entry applies to that date only")
	assert.False(t, w.Contains(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)))
	assert.Equal(t, "2026-12-24", w.String())
}

// TestParseWorkingDates_MixedEntries pins that both forms live in one
// list.
func TestParseWorkingDates_MixedEntries(t *testing.T) {
	w := ParseWorkingDates("12-24, 2026-12-31")

	require.Equal(t, 2, w.Len())
	assert.True(t, w.Contains(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)))
	assert.True(t, w.Contains(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)))
	assert.False(t, w.Contains(time.Date(2027, 12, 31, 0, 0, 0, 0, time.UTC)))
	assert.Equal(t, "12-24, 2026-12-31", w.String())
}

// TestParseWorkingDates_WhitespaceAndEmptyEntries pins that the list
// tolerates the spacing an operator's editor leaves behind.
func TestParseWorkingDates_WhitespaceAndEmptyEntries(t *testing.T) {
	w := ParseWorkingDates("  12-24 ,, 2026-12-31  ,")

	require.Equal(t, 2, w.Len())
	assert.True(t, w.Contains(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)))
	assert.True(t, w.Contains(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)))
}

// TestParseWorkingDates_EmptyList pins that the default — no list —
// holds nothing.
func TestParseWorkingDates_EmptyList(t *testing.T) {
	w := ParseWorkingDates("")

	assert.Equal(t, 0, w.Len())
	assert.Empty(t, w.String())
	assert.False(t, w.Contains(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)))
}

// TestParseWorkingDates_InvalidEntriesAreSkipped pins that a typo is
// logged and dropped instead of stopping the app from booting.
func TestParseWorkingDates_InvalidEntriesAreSkipped(t *testing.T) {
	w := ParseWorkingDates("12-24, not-a-date, 13-45, 2026-02-30, 2026-13-01, 12-24")

	require.Equal(t, 1, w.Len(), "only the valid entry survives")
	assert.True(t, w.Contains(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)))
	assert.Equal(t, "12-24", w.String())
}

// TestWorkingDatesFromEnv pins that the list comes from the
// environment.
func TestWorkingDatesFromEnv(t *testing.T) {
	t.Setenv("HOLIDAY_WORKING_DATES", "12-24, 12-31")

	w := WorkingDatesFromEnv()

	require.Equal(t, 2, w.Len())
	assert.Equal(t, "12-24, 12-31", w.String())
	assert.True(t, w.Contains(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)))
}

// TestWorkingDatesFromEnv_Unset pins that an unset variable leaves the
// list empty.
func TestWorkingDatesFromEnv_Unset(t *testing.T) {
	t.Setenv("HOLIDAY_WORKING_DATES", "")

	assert.Equal(t, 0, WorkingDatesFromEnv().Len())
}

// TestNewService_AppliesTheWorkingDatesFromTheEnvironment pins that
// the service hands the list to the store, so a date the operator
// declared a working day is not a holiday.
func TestNewService_AppliesTheWorkingDatesFromTheEnvironment(t *testing.T) {
	t.Setenv("HOLIDAY_WORKING_DATES", "12-24")

	svc := NewService(nil)
	svc.store.UpdateFeed("https://national", []Holiday{
		{Date: "2026-12-24", Name: "Christmas Eve"},
		{Date: "2026-12-25", Name: "Christmas Day"},
	})

	assert.False(t, svc.IsHoliday("2026-12-24"), "a working day is not a holiday")
	assert.True(t, svc.IsHoliday("2026-12-25"), "the other holidays of the feed survive")
}
