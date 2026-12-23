package calendar

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestICalGenerator_AddSignificantDate pins the shape of the event:
// an all-day VEVENT carrying the operator's title and description.
//
// There is no template override for this event kind — the text is
// operator-authored, not generated — so the generator renders it
// itself.
func TestICalGenerator_AddSignificantDate(t *testing.T) {
	generator := NewICalGenerator()

	date := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	require.NoError(t, generator.AddSignificantDate("item-1", "Leave deadline for January", "Ask before the 15th", date))

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	assert.Contains(t, icalStr, "BEGIN:VEVENT", "the date must render as a VEVENT")
	assert.Contains(t, icalStr, "SUMMARY:Leave deadline for January",
		"the operator's title must be the event's summary")
	assert.Contains(t, icalStr, "Ask before the 15th",
		"the operator's description must reach the event")
	assert.Contains(t, icalStr, "DTSTART;VALUE=DATE:20261220",
		"the event must be an all-day VEVENT on the date it falls on")
}

// TestICalGenerator_AddSignificantDate_SanitisesTitle pins the
// output-sanitisation leg: an operator-authored title cannot forge a
// new ICS line.
func TestICalGenerator_AddSignificantDate_SanitisesTitle(t *testing.T) {
	generator := NewICalGenerator()

	date := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	require.NoError(t, generator.AddSignificantDate("item-1", "Deadline\r\nSUMMARY:forged", "Desc", date))

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	assert.Equal(t, 1, strings.Count(icalStr, "BEGIN:VEVENT"),
		"a CRLF in the title must not produce a second event")
	for line := range strings.SplitSeq(icalStr, "\n") {
		assert.NotEqual(t, "SUMMARY:forged", line,
			"the forged text must stay data, not become a property line of its own")
	}
}

// TestGenerateICalForTokenWithOptions_IncludesSignificantDates pins
// that an occurrence inside the feed's window rides along on the
// member's feed.
func TestGenerateICalForTokenWithOptions_IncludesSignificantDates(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	inWindow := time.Now().UTC().AddDate(0, 0, 3).Format("2006-01-02")
	icsStr, err := GenerateICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{
		SignificantDates: []CalendarSignificantDate{
			{Title: "Leave deadline for January", Description: "Ask before the 15th", Date: inWindow},
		},
	})
	require.NoError(t, err)

	assert.Contains(t, icsStr, "SUMMARY:Leave deadline for January",
		"the significant date must appear on the feed")
}

// TestGenerateOthersICalForTokenWithOptions_IncludesSignificantDates
// pins the team feed carries them too.
func TestGenerateOthersICalForTokenWithOptions_IncludesSignificantDates(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	inWindow := time.Now().UTC().AddDate(0, 0, 3).Format("2006-01-02")
	icsStr, err := GenerateOthersICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{
		SignificantDates: []CalendarSignificantDate{
			{Title: "Office closed for maintenance", Date: inWindow},
		},
	})
	require.NoError(t, err)

	assert.Contains(t, icsStr, "SUMMARY:Office closed for maintenance",
		"the significant date must appear on the team feed")
}
