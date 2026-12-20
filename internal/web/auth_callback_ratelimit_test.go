package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAuthCallbackRoute_RateLimited pins that the OAuth callback is
// rate limited per IP, like the login route.
//
// The callback is the expensive half of the OAuth flow: it validates
// the state cookie and then makes the server call the provider
// (an outbound HTTPS POST) before the state is consumed. Without a
// limit, an attacker who started one login could keep a valid state
// cookie and hammer the callback for ever, making the server talk to
// the provider on every request.
func TestAuthCallbackRoute_RateLimited(t *testing.T) {
	db, cleanup := setupRouteAuditDB(t)
	defer cleanup()
	h, _ := newRouteAuditHandler(t, db)

	codes := make([]int, 0, defaultAuthRateLimit+1)
	for range defaultAuthRateLimit + 1 {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet,
			"/auth/callback?code=garbage&state=some-state&provider=fake", nil)
		h.Router().ServeHTTP(rec, req)
		codes = append(codes, rec.Code)
	}

	last := codes[len(codes)-1]
	assert.Equal(t, http.StatusTooManyRequests, last,
		"the callback must be rate limited; got status codes %v", codes)
}

// TestAuthCallbackRoute_HasItsOwnRateLimitBucket pins that the two
// halves of a login cost one token each and not two.
//
// The callback used to share the login route's bucket, so a login
// (the initiation plus the callback) cost two tokens out of the ten
// the bucket had: five logins per minute per client. Behind the
// TLS-terminating proxy the app documents, every request arrives
// from the proxy's address, so that bucket was the whole team's.
func TestAuthCallbackRoute_HasItsOwnRateLimitBucket(t *testing.T) {
	db, cleanup := setupRouteAuditDB(t)
	defer cleanup()
	h, _ := newRouteAuditHandler(t, db)

	// Fill the login route's bucket.
	for range defaultAuthRateLimit {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/auth/login/fake", nil)
		h.Router().ServeHTTP(rec, req)
		require.NotEqual(t, http.StatusTooManyRequests, rec.Code,
			"the login route must still admit %d requests", defaultAuthRateLimit)
	}

	// The callback has a bucket of its own, so it is still admitted.
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet,
		"/auth/callback?code=garbage&state=some-state&provider=fake", nil)
	h.Router().ServeHTTP(rec, req)
	assert.NotEqual(t, http.StatusTooManyRequests, rec.Code,
		"the callback must have a rate-limit bucket of its own")
}
