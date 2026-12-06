package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
)

// TestCalendarFeed_RateLimitedPerToken pins the fix for the unbounded
// public feed: a token that burns its bucket gets 429s, while a
// different token is unaffected. Keying on the client IP instead
// would put every subscriber in one bucket behind the ingress proxy.
func TestCalendarFeed_RateLimitedPerToken(t *testing.T) {
	db, err := database.New(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctx := context.Background()
	_, err = db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	m, err := db.GetMemberByEmail(ctx, "alice@example.com")
	require.NoError(t, err)

	h, err := NewHandlerConfig(HandlerConfig{
		DB:             db,
		AuthManager:    &auth.AuthManager{},
		AuthMiddleware: &auth.Middleware{},
		Development:    true,
	})
	require.NoError(t, err)

	tokenA, err := db.CreateCalendarSubscription(ctx, m.ID)
	require.NoError(t, err)
	tokenB, err := db.CreateCalendarSubscription(ctx, m.ID)
	require.NoError(t, err)

	get := func(token string) int {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/calendar/"+token+"/ics", nil)
		rr := httptest.NewRecorder()
		h.Router().ServeHTTP(rr, req)
		return rr.Code
	}

	// Token A burns its burst.
	sawLimit := false
	for range calendarFeedRateBurst + 5 {
		if get(tokenA) == http.StatusTooManyRequests {
			sawLimit = true
			break
		}
	}
	require.True(t, sawLimit, "a token that polls in a loop must be rate limited")

	// Token B still works: the buckets are per token.
	assert.NotEqual(t, http.StatusTooManyRequests, get(tokenB),
		"a different subscription token must have its own bucket")
}
