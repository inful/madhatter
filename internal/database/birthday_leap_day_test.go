package database

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGetUpcomingBirthdays_Feb29FallsOnFeb28InANonLeapYear pins
// the leap-day collapse.
//
// A member born on February 29 has their birthday on the 29th in a
// leap year and on the 28th in the three years out of four that are
// not leap years. The helper that decides the day said it did the
// collapse — and did not: it returned the stored month and day, so
// the banner (and the calendar event) never appeared for a
// February-29 birthday in a non-leap year.
func TestGetUpcomingBirthdays_Feb29FallsOnFeb28InANonLeapYear(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	birthdate := time.Date(2000, 2, 29, 0, 0, 0, 0, time.UTC)
	_, err := db.AddTeamMember(ctx, "Leap", "leap@example.com", &birthdate)
	require.NoError(t, err)

	// 2027 is not a leap year: the birthday is on February 28.
	nonLeap := time.Date(2027, 2, 28, 0, 0, 0, 0, time.UTC)
	got, err := db.GetUpcomingBirthdays(ctx, nonLeap, 0)
	require.NoError(t, err)
	require.Len(t, got, 1, "the birthday must be on February 28 in a non-leap year")
	assert.Equal(t, "02-28", got[0].BirthdayMonthDay)
	assert.Equal(t, 0, got[0].DaysUntil)

	// 2028 is a leap year: the birthday is on February 29.
	leap := time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC)
	got, err = db.GetUpcomingBirthdays(ctx, leap, 0)
	require.NoError(t, err)
	require.Len(t, got, 1, "the birthday must be on February 29 in a leap year")
	assert.Equal(t, "02-29", got[0].BirthdayMonthDay)
	assert.Equal(t, 0, got[0].DaysUntil)
}
