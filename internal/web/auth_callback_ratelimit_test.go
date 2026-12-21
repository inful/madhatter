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

// TestLoginRoute_RateLimitsPerForwardedClientIP pins that the login
// limiter keys on the client the proxy reports.
//
// The app runs behind the TLS-terminating proxy it documents, so every
// request arrives from the proxy's address: a per-peer bucket was the
// whole team's, and ten logins a minute for everybody.
func TestLoginRoute_RateLimitsPerForwardedClientIP(t *testing.T) {
	db, cleanup := setupRouteAuditDB(t)
	defer cleanup()
	h, _ := newRouteAuditHandler(t, db)

	login := func(client string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/auth/login/fake", nil)
		// The request arrives from the proxy, on the private network
		// the app is deployed behind.
		req.RemoteAddr = "10.0.0.1:1234"
		req.Header.Set("X-Forwarded-For", client)
		h.Router().ServeHTTP(rec, req)
		return rec.Code
	}

	// Fill the first client's bucket.
	for range defaultAuthRateLimit {
		require.NotEqual(t, http.StatusTooManyRequests, login("203.0.113.9"),
			"the login route must admit %d requests per client", defaultAuthRateLimit)
	}

	// The next request from the same client is refused.
	assert.Equal(t, http.StatusTooManyRequests, login("203.0.113.9"),
		"the client that used up its bucket must be refused")

	// Another client behind the same proxy has its own bucket.
	assert.NotEqual(t, http.StatusTooManyRequests, login("203.0.113.10"),
		"another client behind the same proxy must have its own bucket")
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
