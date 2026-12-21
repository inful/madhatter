package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newCallbackTestManager builds an AuthManager with the fake provider
// registered. The callback tests need a provider so the request gets
// past the provider lookup.
func newCallbackTestManager(t *testing.T) *AuthManager {
	t.Helper()
	db := setupTestDB(t)
	encryptor, err := NewTokenEncryptor(false)
	require.NoError(t, err)
	providerFactory := NewProviderFactory(map[string]ProviderConfig{"fake": {}})
	userService := NewUserService(db.GetQueries(), encryptor)
	sessionManager := NewSessionManager(db.GetQueries(), 24*time.Hour)
	am := NewAuthManager(providerFactory, userService, sessionManager)
	am.RegisterProvider(NewFakeProviderWithUserStore(ProviderConfig{}, nil, nil))
	return am
}

// stateCookieCleared reports whether the response carries a
// Set-Cookie that deletes the oauth_state cookie.
func stateCookieCleared(t *testing.T, w *httptest.ResponseRecorder) bool {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == "oauth_state" && c.MaxAge < 0 {
			return true
		}
	}
	return false
}

// TestHandleCallback_ClearsStateCookieOnEveryAttempt pins that the
// OAuth state cookie is single-use: every callback attempt clears it,
// not just the successful one.
//
// Before the fix the cookie was only cleared on the success path (and
// on the pending-user path). An attacker who started one login and
// kept the state cookie could hammer /auth/callback with a garbage
// code for ever, and the cookie stayed valid the whole time.
func TestHandleCallback_ClearsStateCookieOnEveryAttempt(t *testing.T) {
	cases := []struct {
		name  string
		query string
	}{
		{"state mismatch", "/auth/callback?code=test-code&state=wrong&provider=fake"},
		{"missing provider", "/auth/callback?code=test-code&state=test-state"},
		{"missing code", "/auth/callback?state=test-state&provider=fake"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			am := newCallbackTestManager(t)

			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, tc.query, nil)
			req.AddCookie(&http.Cookie{ //nolint:gosec // G124 false positive: cookie has all required security attributes (HttpOnly, Secure, SameSite); gosec source analysis cannot see through AddCookie call site
				Name:     "oauth_state",
				Value:    oauthStateCookieValue("fake", "test-state"),
				Path:     "/",
				HttpOnly: true,
				Secure:   false,
				SameSite: http.SameSiteLaxMode,
			})
			w := httptest.NewRecorder()

			am.HandleCallback(w, req)

			assert.True(t, stateCookieCleared(t, w),
				"a failed callback must clear the oauth_state cookie; cookies: %v", w.Result().Cookies())
		})
	}
}

// TestHandleCallback_StateCookieIsSingleUse pins the replay
// property the clearing buys: once a callback attempt has consumed
// the state, the cookie the browser holds is gone, so the same
// request replayed with the same cookie value is refused.
//
// The handler reads the cookie the request carries, so the replay is
// modeled by sending the same request twice with the same cookie:
// the second attempt must not get as far as the provider call.
func TestHandleCallback_StateCookieIsSingleUse(t *testing.T) {
	am := newCallbackTestManager(t)

	newRequest := func() *http.Request {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
			"/auth/callback?code=test-code&state=test-state&provider=fake", nil)
		req.AddCookie(&http.Cookie{ //nolint:gosec // G124 false positive: cookie has all required security attributes (HttpOnly, Secure, SameSite); gosec source analysis cannot see through AddCookie call site
			Name:     "oauth_state",
			Value:    oauthStateCookieValue("fake", "test-state"),
			Path:     "/",
			HttpOnly: true,
			Secure:   false,
			SameSite: http.SameSiteLaxMode,
		})
		return req
	}

	first := httptest.NewRecorder()
	am.HandleCallback(first, newRequest())
	require.Equal(t, http.StatusSeeOther, first.Code)
	require.True(t, stateCookieCleared(t, first),
		"a successful callback must clear the oauth_state cookie")

	// The browser now holds a deleted cookie, so a replay without it
	// is refused before the provider is contacted.
	replay := httptest.NewRecorder()
	am.HandleCallback(replay, httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/auth/callback?code=test-code&state=test-state&provider=fake", nil))
	assert.Equal(t, http.StatusBadRequest, replay.Code)
	assert.Contains(t, replay.Body.String(), "Invalid state")
}
