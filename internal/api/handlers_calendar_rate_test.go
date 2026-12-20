package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"
)

// TestAPICalendarFeed_IsRateLimited pins that the API's ICS feed is
// limited like the web feeds.
//
// The web feeds are limited to 1 request a second per subscription
// token because each request walks ~90 days of presence data. The
// API twin had no limit at all, so a single poller could take the
// server's whole capacity.
func TestAPICalendarFeed_IsRateLimited(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	token, err := server.db.CreateCalendarSubscription(ctx, memberID)
	if err != nil {
		t.Fatal(err)
	}

	api := humatest.Wrap(t, server.api)
	url := "/api/v1/calendar/" + token + "/ics"

	// The burst allowance is 30; the 31st request in the same second
	// must be refused.
	limited := 0
	for range 40 {
		resp := api.Get(url)
		if resp.Code == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited == 0 {
		t.Fatal("the API's ICS feed must be rate limited")
	}
}

// TestAPICalendarFeed_RateLimitIsPerToken pins that one token's
// poller does not lock out another token's.
func TestAPICalendarFeed_RateLimitIsPerToken(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := server.db.CreateCalendarSubscription(ctx, memberID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := server.db.CreateCalendarSubscription(ctx, memberID)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("the two tokens must differ")
	}

	api := humatest.Wrap(t, server.api)

	// Burn the first token's bucket.
	for range 40 {
		api.Get("/api/v1/calendar/" + first + "/ics")
	}

	// The other token still works.
	resp := api.Get("/api/v1/calendar/" + second + "/ics")
	if resp.Code == http.StatusTooManyRequests {
		t.Fatal("one token's poller must not lock out another's")
	}
}
