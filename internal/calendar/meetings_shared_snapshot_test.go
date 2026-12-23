package calendar

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMeetingDescription_TextAndHTMLShareOneSnapshot pins that the
// text and the HTML of a meeting come from ONE snapshot of the day.
//
// The day's data used to be built twice — once for the text template
// and once for the HTML template — so the day's presence was read
// twice per meeting, and the two renders could disagree about who was
// there. Here the database is closed after the snapshot is taken: the
// renders must still succeed, because they need nothing but the
// snapshot.
func TestMeetingDescription_TextAndHTMLShareOneSnapshot(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	day := time.Now().UTC().AddDate(0, 0, 7)
	dateStr := day.Format(meetingDateLayout)

	opts := MeetingsOptions{}
	src, err := newMeetingsSource(ctx, db)
	require.NoError(t, err)
	data, err := buildMeetingDescriptionData(ctx, src, dateStr, morningMeetingSummary, morningMeetingSeedKey, true, opts)
	require.NoError(t, err)

	// The snapshot is taken; the database goes away.
	require.NoError(t, db.Close())

	text, err := buildMeetingDescription(data, opts)
	require.NoError(t, err, "the text render must not read the database")
	html, err := buildMeetingDescriptionHTML(data, opts)
	require.NoError(t, err, "the HTML render must not read the database")

	// Both renders carry the same people.
	assert.Contains(t, text, "Alice", "the text render carries the day's data")
	assert.Contains(t, html, "Alice", "the HTML render carries the same day's data")
}
