package calendar

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestComputePresenceSnapshot_AContractualWFHDayIsAtHome pins that a
// member whose contractual weekday covers the day is at home in the
// feed, even when the materialiser has not written the row yet.
//
// The feed counted only the rows that existed, so a member with a
// contracted Wednesday was in the office in the feed's own "on site"
// count and at home on the dashboard. The materialiser only covers
// the settlement window (7 days), so every day past it disagreed.
func TestComputePresenceSnapshot_AContractualWFHDayIsAtHome(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// A Wednesday far enough out that the materialiser has not
	// reached it: no row exists for the day.
	day := time.Now().UTC().AddDate(0, 0, 21)
	for day.Weekday() != time.Wednesday {
		day = day.AddDate(0, 0, 1)
	}
	dateStr := day.Format("2006-01-02")

	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, aliceID, database.RecurringWFHDays{
		Wednesday: true,
	}))

	b := newPresenceBuilder(db, nil, "seed")
	snap, err := b.SnapshotFor(ctx, dateStr)
	require.NoError(t, err)

	assert.Equal(t, 2, snap.TotalActive)
	assert.Len(t, snap.WFH, 1, "the member with the contractual Wednesday is at home")
	assert.Equal(t, "Alice", snap.WFH[0].Name)
	assert.Len(t, snap.OnSite, 1, "only the member without a contractual day is in the office")
	assert.Equal(t, "Bob", snap.OnSite[0].Name)
}

// TestComputePresenceSnapshot_AWithdrawnDayIsNotAtHome pins that a
// member who withdrew their recurring day is in the office.
//
// The withdrawal is the member's own decision and it wins over the
// contractual weekday: the row is there, in the "withdrawn" state.
func TestComputePresenceSnapshot_AWithdrawnDayIsNotAtHome(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	day := time.Now().UTC().AddDate(0, 0, 21)
	for day.Weekday() != time.Wednesday {
		day = day.AddDate(0, 0, 1)
	}
	dateStr := day.Format("2006-01-02")

	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, aliceID, database.RecurringWFHDays{
		Wednesday: true,
	}))
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, aliceID, dateStr, time.Now().UTC()))
	rows, err := db.GetWFHRequestsByDate(ctx, dateStr)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NoError(t, db.WithdrawOwnWFHRequest(ctx, rows[0].ID, aliceID))

	b := newPresenceBuilder(db, nil, "seed")
	snap, err := b.SnapshotFor(ctx, dateStr)
	require.NoError(t, err)

	assert.Len(t, snap.OnSite, 1, "a withdrawn recurring day means the member is coming in")
	assert.Empty(t, snap.WFH)
}
