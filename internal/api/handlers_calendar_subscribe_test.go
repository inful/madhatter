package api

import (
	"net/http"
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

// TestSubscribeCalendar_ForAMemberThatIsNotOnFileAnswers400 pins that
// a member that is not on file is a 400, not a 500.
//
// The endpoint turned the database's "no such member" into a server
// fault: the caller got a 500 and the operator got a tracker event
// for their own typo. The web's equivalent answers 400.
func TestSubscribeCalendar_ForAMemberThatIsNotOnFileAnswers400(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	input := &SubscribeCalendarInput{}
	input.Body.MemberID = "00000000-0000-0000-0000-000000000000"

	_, err := server.handleSubscribeCalendar(ctx, input)
	require.Error(t, err)
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err),
		"a member that is not on file must be a 400")
}

// TestSubscribeCalendar_ResolveMemberID_DBFailureReturns500 pins that
// a database failure while resolving the caller's member is a 500, not
// a 403.
//
// The calendar endpoint had its own copy of the resolver, and it
// answered 403 for every error from the lookup.
func TestSubscribeCalendar_ResolveMemberID_DBFailureReturns500(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := memberSessionContext(t, server, "subscriber@example.com", false)

	require.NoError(t, server.db.Close())

	_, err := server.handleSubscribeCalendar(ctx, &SubscribeCalendarInput{})
	require.Error(t, err)
	assert.Equal(t, http.StatusInternalServerError, statusOf(t, err),
		"a database failure must be a 500")
}
