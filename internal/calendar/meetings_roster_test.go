package calendar

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGetPresenceForDate_UsesTheRosterItIsGiven pins that the day's
// presence comes from the roster the caller hands over.
//
// The roster is the same for every day of a feed, so it is loaded
// once and carried along. It was loaded once per day before, and a
// feed covers ninety days: the public feed asked the database for
// the team once for every day it rendered.
//
// The test passes a roster the database does not have: the presence
// must come from the roster, not from a fresh query.
func TestGetPresenceForDate_UsesTheRosterItIsGiven(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	// The database has no members at all.
	roster := []database.TeamMember{{ID: "member-1", Name: "Alice", Email: "alice@example.com"}}
	src := &meetingsSource{db: db, members: roster}

	day := time.Now().UTC().AddDate(0, 0, 7).Format(meetingDateLayout)
	present, away, err := getPresenceForDate(ctx, src, day)
	require.NoError(t, err)

	assert.Len(t, present, 1, "the member of the roster must be present")
	assert.Equal(t, "Alice", present[0].Name)
	assert.Empty(t, away, "nobody is away")
}
