package calendar

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPresenceSnapshot_TwoMembersWithTheSameName pins that the day's
// HAT is found by their id.
//
// Two members can carry the same display name — only the address is
// unique. The snapshot used to look the HAT up by name and took
// whichever came first in the roster: the feed said the wrong person
// was on duty, and it did not say that nobody was covering.
func TestPresenceSnapshot_TwoMembersWithTheSameName(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	// Two colleagues with the same name.
	_, err := db.AddTeamMember(ctx, "Alex", "alex.one@example.com", nil)
	require.NoError(t, err)
	second, err := db.AddTeamMember(ctx, "Alex", "alex.two@example.com", nil)
	require.NoError(t, err)

	// The second one is on duty that day.
	date := "2026-07-20"
	_, err = db.CreateRotaAssignment(ctx, date, second, false, nil)
	require.NoError(t, err)

	name, id, isCover, err := getHATForDate(ctx, db, date)
	require.NoError(t, err)
	assert.Equal(t, "Alex", name)
	assert.Equal(t, second, id, "the HAT is the member on duty, not the first with that name")
	assert.False(t, isCover)

	// And the snapshot resolves the same member.
	builder := newPresenceBuilder(db, nil, "seed")
	snapshot, err := builder.SnapshotFor(ctx, date)
	require.NoError(t, err)
	assert.Equal(t, second, snapshot.HATMemberID,
		"the snapshot must resolve the HAT by id")
}
