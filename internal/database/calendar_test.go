package database

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateCalendarSubscription_Success(t *testing.T) {
	// Arrange
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// Act
	token, err := db.CreateCalendarSubscription(ctx, memberID)

	// Assert
	require.NoError(t, err)
	require.NotEmpty(t, token)

	// Verify in database
	member, err := db.GetMemberByToken(ctx, token)
	require.NoError(t, err)
	require.Equal(t, memberID, member.ID)
	require.Equal(t, "Alice", member.Name)
}

func TestCreateCalendarSubscription_InvalidMember(t *testing.T) {
	// Arrange
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	// Act
	_, err := db.CreateCalendarSubscription(ctx, "nonexistent")

	// Assert
	require.Error(t, err)
	require.Contains(t, err.Error(), "member not found")
}

func TestGetMemberByToken_Found(t *testing.T) {
	// Arrange
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, _ := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	token, _ := db.CreateCalendarSubscription(ctx, memberID)

	// Act
	member, err := db.GetMemberByToken(ctx, token)

	// Assert
	require.NoError(t, err)
	require.Equal(t, memberID, member.ID)
	require.Equal(t, "Alice", member.Name)
	require.Equal(t, "alice@example.com", member.Email)
	require.True(t, member.IsActive)
}

// TestGetMemberByToken_DeactivatedMember pins that switching a
// member off also switches their calendar feed off.
//
// The feed URL is public and the token in its path is the only
// authentication it has. Deleting the member took the subscription
// with it (ON DELETE CASCADE); deactivating them did not, so the feed
// kept serving the whole team's rota to somebody the app had already
// switched off.
func TestGetMemberByToken_DeactivatedMember(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, _ := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	token, _ := db.CreateCalendarSubscription(ctx, memberID)

	require.NoError(t, db.GetQueries().DeactivateTeamMember(ctx, memberID))

	_, err := db.GetMemberByToken(ctx, token)

	require.Error(t, err, "a deactivated member's feed must not resolve")
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestGetMemberByToken_NotFound(t *testing.T) {
	// Arrange
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	// Act
	_, err := db.GetMemberByToken(ctx, "nonexistent-token")

	// Assert
	require.Error(t, err)
}

func TestGetCalendarSubscriptionOperations(t *testing.T) {
	// Arrange
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, _ := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)

	// Act - Create subscription
	token, err := db.CreateCalendarSubscription(ctx, memberID)
	require.NoError(t, err)
	require.NotEmpty(t, token)

	// Verify subscription exists
	member, err := db.GetMemberByToken(ctx, token)
	require.NoError(t, err)
	require.Equal(t, memberID, member.ID)

	// Test duplicate subscription (should work - multiple tokens per member)
	token2, err := db.CreateCalendarSubscription(ctx, memberID)
	require.NoError(t, err)
	require.NotEmpty(t, token2)
	require.NotEqual(t, token, token2)
}

// TestGetOrCreateCalendarSubscription_ReusesTheMembersFeed pins that
// a member has one feed, not one per call.
//
// A subscription row is a live, publicly-readable URL whose token is
// the only auth, so minting a new one per call left a member with a
// feed URL per call — and every earlier token stayed live until the
// cleanup reaped it. The CLI minted one per run.
func TestGetOrCreateCalendarSubscription_ReusesTheMembersFeed(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	first, err := db.GetOrCreateCalendarSubscription(ctx, memberID)
	require.NoError(t, err)
	require.NotEmpty(t, first)

	second, err := db.GetOrCreateCalendarSubscription(ctx, memberID)
	require.NoError(t, err)
	assert.Equal(t, first, second, "the member's own feed is handed out again")

	subs, err := db.GetSubscriptionsByMemberID(ctx, memberID)
	require.NoError(t, err)
	assert.Len(t, subs, 1, "a member has one feed, not one per call")
}

// TestGetOrCreateCalendarSubscription_UnknownMember pins that the
// helper refuses a member that is not on file.
func TestGetOrCreateCalendarSubscription_UnknownMember(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupTestDB(t)
	defer cleanup()

	_, err := db.GetOrCreateCalendarSubscription(ctx, "nonexistent")
	require.ErrorIs(t, err, ErrMemberNotFound)
}

func TestCalendarSubscriptionLifecycle(t *testing.T) {
	// Arrange
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, _ := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	token, _ := db.CreateCalendarSubscription(ctx, memberID)

	// Act - Verify we can get member by token
	member, err := db.GetMemberByToken(ctx, token)
	require.NoError(t, err)
	require.Equal(t, "Alice", member.Name)

	// Verify token is unique
	member2, err := db.GetMemberByToken(ctx, "wrong-token")
	require.Error(t, err)
	require.Nil(t, member2)
}

func TestGetUpcomingAssignments_WithCovers(t *testing.T) {
	// Arrange
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, _ := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	coverMemberID, _ := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)

	// Create original assignment (tomorrow)
	tomorrow := time.Now().UTC().AddDate(0, 0, 1).Format("2006-01-02")
	originalID, _ := db.CreateRotaAssignment(ctx, tomorrow, memberID, false, nil)

	// Create cover assignment (same day)
	_, _ = db.CreateRotaAssignment(ctx, tomorrow, coverMemberID, true, &originalID)

	// Act
	assignments, err := db.GetUpcomingAssignments(ctx, memberID, 10)

	// Assert - Should only get original assignment, not cover
	require.NoError(t, err)
	require.Len(t, assignments, 1)
	require.Equal(t, originalID, assignments[0].ID)
	require.False(t, assignments[0].IsCover)
}

// TestGetUpcomingAssignments_CarriesTheSwappedFlag pins that the
// swapped flag survives the mapping.
//
// The query selects is_swapped and the mapper dropped it, so the row
// said "not swapped" for every assignment. The five other mappers in
// this package carry it; the calendar feed's query did not.
func TestGetUpcomingAssignments_CarriesTheSwappedFlag(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	tomorrow := time.Now().UTC().AddDate(0, 0, 1).Format("2006-01-02")
	assignmentID, err := db.CreateRotaAssignment(ctx, tomorrow, memberID, false, nil)
	require.NoError(t, err)

	_, err = db.ExecContext(ctx, "UPDATE rota_assignments SET is_swapped = 1 WHERE id = ?", assignmentID)
	require.NoError(t, err)

	assignments, err := db.GetUpcomingAssignments(ctx, memberID, 10)
	require.NoError(t, err)
	require.Len(t, assignments, 1)
	assert.True(t, assignments[0].IsSwapped, "the swapped flag must survive the mapping")
}

func TestGetUpcomingAssignments_BeyondRange(t *testing.T) {
	// Arrange
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, _ := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)

	// Create assignment 15 days in future
	fifteenDaysAway := time.Now().UTC().AddDate(0, 0, 15).Format("2006-01-02")
	_, _ = db.CreateRotaAssignment(ctx, fifteenDaysAway, memberID, false, nil)

	// Act - Get only 10 days ahead
	assignments, err := db.GetUpcomingAssignments(ctx, memberID, 10)

	// Assert
	require.NoError(t, err)
	require.Empty(t, assignments) // Should not include 15-day future assignment
}

// TestGetCoveredOriginalIDsInRange covers the SQL helper backing
// issue #54's calendar cover-suppression. The query returns the
// set of original (is_cover=0) assignment IDs that have at least
// one cover row in the given date range. Used by the calendar
// generators to suppress the redundant "HAT day (original)" event
// from the rendered feed on a day the original was covered.
func TestGetCoveredOriginalIDsInRange(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// Pick a future weekday so the cover is unambiguously inside
	// the date range under test (no weekend-skipping noise).
	date := time.Now().AddDate(0, 0, 5)
	for date.Weekday() == time.Saturday || date.Weekday() == time.Sunday {
		date = date.AddDate(0, 0, 1)
	}
	dateStr := date.Format("2006-01-02")

	// Original covered by Bob.
	originalID, err := db.CreateRotaAssignment(ctx, dateStr, aliceID, false, nil)
	require.NoError(t, err)
	_, err = db.CreateRotaAssignment(ctx, dateStr, bobID, true, &originalID)
	require.NoError(t, err)

	// Uncovered original further out.
	uncoveredDate := date.AddDate(0, 0, 5).Format("2006-01-02")
	for {
		parsed, _ := time.Parse("2006-01-02", uncoveredDate)
		if parsed.Weekday() != time.Saturday && parsed.Weekday() != time.Sunday {
			break
		}
		uncoveredDate = parsed.AddDate(0, 0, 1).Format("2006-01-02")
	}
	uncoveredID, err := db.CreateRotaAssignment(ctx, uncoveredDate, aliceID, false, nil)
	require.NoError(t, err)

	start := time.Now().UTC().Format("2006-01-02")
	end := time.Now().UTC().AddDate(0, 0, 30).Format("2006-01-02")

	got, err := db.GetCoveredOriginalIDsInRange(ctx, start, end)
	require.NoError(t, err)

	_, hasCovered := got[originalID]
	assert.True(t, hasCovered,
		"covered original ID must appear in the result set (calendar will use this to suppress it)")
	_, hasUncovered := got[uncoveredID]
	assert.False(t, hasUncovered,
		"uncovered original ID must not appear — only IDs with a cover row in the range are returned")
}

// TestGetCoveredOriginalIDsInRange_OutsideRange pins the date-range
// filter: a cover whose date is outside the [start, end] window must
// not cause its original to surface. Otherwise the calendar
// generator would suppress an original whose cover sits outside the
// lookahead horizon (and the user would have NO event at all for
// that day in the upcoming-feed case).
func TestGetCoveredOriginalIDsInRange_OutsideRange(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// Cover sits 60 days out; the query window is the next 30
	// days.
	farDate := time.Now().UTC().AddDate(0, 0, 60).Format("2006-01-02")
	for {
		parsed, _ := time.Parse("2006-01-02", farDate)
		if parsed.Weekday() != time.Saturday && parsed.Weekday() != time.Sunday {
			break
		}
		farDate = parsed.AddDate(0, 0, 1).Format("2006-01-02")
	}
	originalID, err := db.CreateRotaAssignment(ctx, farDate, aliceID, false, nil)
	require.NoError(t, err)
	_, err = db.CreateRotaAssignment(ctx, farDate, bobID, true, &originalID)
	require.NoError(t, err)

	start := time.Now().UTC().Format("2006-01-02")
	end := time.Now().UTC().AddDate(0, 0, 30).Format("2006-01-02")

	got, err := db.GetCoveredOriginalIDsInRange(ctx, start, end)
	require.NoError(t, err)
	assert.Empty(t, got, "a cover outside the range must not cause its original to be suppressed")
}

// TestGetSubscriptionActivityByMember_OnlyTheActiveSubscribers pins
// that the map holds the members whose feeds were used since the
// cutoff.
//
// The map used to hold every member with a subscription row, with both
// flags false — so "is this member in the map?" answered yes for a
// member who has not polled a feed for weeks.
func TestGetSubscriptionActivityByMember_OnlyTheActiveSubscribers(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupTestDB(t)
	defer cleanup()

	activeID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	staleID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	activeToken, err := db.CreateCalendarSubscription(ctx, activeID)
	require.NoError(t, err)
	_, err = db.CreateCalendarSubscription(ctx, staleID)
	require.NoError(t, err)

	// One feed was polled yesterday; the other never was.
	_, err = db.ExecContext(ctx,
		"UPDATE calendar_subscriptions SET last_used_rota_at = ? WHERE token = ?",
		time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02 15:04:05"), activeToken)
	require.NoError(t, err)

	activity, err := db.GetSubscriptionActivityByMember(ctx, time.Now().UTC().AddDate(0, 0, -7))
	require.NoError(t, err)

	require.Contains(t, activity, activeID)
	assert.True(t, activity[activeID].RotaActive)
	assert.NotContains(t, activity, staleID,
		"a member whose feed was never polled is not an active subscriber")
}
