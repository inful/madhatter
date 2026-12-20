package calendar

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/inful/madhatter/internal/database"
)

// nextWeekdayOn returns the next date on or after from that falls on
// the given weekday.
func nextWeekdayOn(from time.Time, weekday time.Weekday) time.Time {
	day := from
	for day.Weekday() != weekday {
		day = day.AddDate(0, 0, 1)
	}
	return day
}

// TestGenerateICalForTokenWithOptions_DoesNotMutate pins that a feed
// request is read-only.
//
// The feed used to materialize the recurring WFH rows for every date
// in its window and run the seat-cap picker for it, then re-read the
// snapshot: the same three queries ran twice per date, 64 picker runs
// per request with the default 90-day window, and the cost grew with
// the subscriber count for ever. The WFH scheduler runs the same picker
// every 15 minutes anyway.
//
// The feed now takes the read-only snapshot: it changes no WFH row.
func TestGenerateICalForTokenWithOptions_DoesNotMutate(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// Alice has a contractual Wednesday, and she is on duty that day:
	// the recurring-WFH materializer would insert a row for it if the
	// feed asked for one.
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, aliceID, database.RecurringWFHDays{
		Wednesday: true,
	}))
	wednesday := nextWeekdayOn(time.Now().UTC(), time.Wednesday)
	_, err = db.CreateRotaAssignment(ctx, wednesday.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)

	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	before, err := db.GetAllWFHRequests(ctx)
	require.NoError(t, err)

	icsStr, err := GenerateICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{})
	require.NoError(t, err)

	after, err := db.GetAllWFHRequests(ctx)
	require.NoError(t, err)
	assert.Len(t, after, len(before),
		"the feed must not materialize recurring WFH rows")
	assert.Contains(t, icsStr, "Support duty",
		"the feed must still render the member's duty days")
}

// TestGenerateOthersICalForTokenWithOptions_DoesNotMutate is the team
// feed's half of the same contract.
func TestGenerateOthersICalForTokenWithOptions_DoesNotMutate(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, bobID, database.RecurringWFHDays{
		Wednesday: true,
	}))
	wednesday := nextWeekdayOn(time.Now().UTC(), time.Wednesday)
	_, err = db.CreateRotaAssignment(ctx, wednesday.Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)

	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	before, err := db.GetAllWFHRequests(ctx)
	require.NoError(t, err)

	icsStr, err := GenerateOthersICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{})
	require.NoError(t, err)

	after, err := db.GetAllWFHRequests(ctx)
	require.NoError(t, err)
	assert.Len(t, after, len(before),
		"the team feed must not materialize recurring WFH rows")
	assert.Contains(t, icsStr, "Support duty",
		"the team feed must still render the duty days")
}
