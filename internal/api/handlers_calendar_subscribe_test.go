package api

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSubscribeCalendar_ReusesTheMembersFeed pins that the endpoint
// does not mint a new feed every time it is called.
//
// Every row is a live, publicly-readable feed URL whose token is the
// only auth, and the rows are only reaped by the admin-triggered
// stale-subscription cleanup — 90 days later. Five calls meant five
// live URLs for the same member. The web path reuses the member's
// subscription; the API did not.
func TestSubscribeCalendar_ReusesTheMembersFeed(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	input := &SubscribeCalendarInput{}
	input.Body.MemberID = aliceID

	var token string
	for range 3 {
		resp, subErr := server.handleSubscribeCalendar(ctx, input)
		require.NoError(t, subErr)
		require.NotNil(t, resp)
		if token == "" {
			token = resp.Body.Token
			continue
		}
		assert.Equal(t, token, resp.Body.Token,
			"the member's feed token must not change from call to call")
	}

	subs, err := server.db.GetSubscriptionsByMemberID(ctx, aliceID)
	require.NoError(t, err)
	assert.Len(t, subs, 1,
		"the member must have one feed, not one per call")
}
