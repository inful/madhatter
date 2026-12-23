package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCalendarFeed_WebAndAPIShareOneBucket pins that a subscription
// token has one allowance across both feeds.
//
// The web feeds and the API feed each built their own bucket, so a
// subscriber that polled both had two allowances: the work the limit
// exists to bound — ~90 days of presence data per request — could be
// done twice as fast.
func TestCalendarFeed_WebAndAPIShareOneBucket(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()
	ctx := context.Background()

	memberID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	token, err := server.db.CreateCalendarSubscription(ctx, memberID)
	require.NoError(t, err)

	get := func(path string) int {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
		rr := httptest.NewRecorder()
		server.router.ServeHTTP(rr, req)
		return rr.Code
	}

	// The web feed burns the token's burst.
	webFeed := "/calendar/" + token + "/ics"
	for range apiFeedRateBurst + 5 {
		if get(webFeed) == http.StatusTooManyRequests {
			break
		}
	}
	require.Equal(t, http.StatusTooManyRequests, get(webFeed),
		"the web feed must rate limit the token")

	// The API feed shares the bucket: it is limited too.
	assert.Equal(t, http.StatusTooManyRequests,
		get("/api/v1/calendar/"+token+"/ics"),
		"the API feed must share the token's bucket with the web feed")
}
