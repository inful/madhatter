package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHandleCallback_StateMintedForAnotherProviderIsRefused pins the
// provider binding of the state cookie.
//
// The callback takes the provider from the query string, so before the
// fix a state minted for one provider could complete a callback for
// another: the code would then be exchanged against the wrong
// provider's token endpoint. The state cookie now carries the provider
// it was minted for, and the two must agree.
func TestHandleCallback_StateMintedForAnotherProviderIsRefused(t *testing.T) {
	am := newCallbackTestManager(t)

	// The state was minted for forgejo; the callback names fake.
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/auth/callback?code=test-code&state=test-state&provider=fake", nil)
	req.AddCookie(&http.Cookie{ //nolint:gosec // G124 false positive: cookie has all required security attributes (HttpOnly, Secure, SameSite); gosec source analysis cannot see through AddCookie call site
		Name:     "oauth_state",
		Value:    oauthStateCookieValue("forgejo", "test-state"),
		Path:     "/",
		HttpOnly: true,
		Secure:   false,
		SameSite: http.SameSiteLaxMode,
	})
	w := httptest.NewRecorder()

	am.HandleCallback(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "State mismatch",
		"a state minted for another provider must be refused")
}

// TestHandleCallback_ProviderErrorIsReported pins that the provider's
// own error is read.
//
// A user who declines consent comes back with
// "?error=access_denied&error_description=...". Before the fix the
// handler never looked at the error parameter and answered
// "Authorization code required", which says nothing about what
// happened.
func TestHandleCallback_ProviderErrorIsReported(t *testing.T) {
	am := newCallbackTestManager(t)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/auth/callback?state=test-state&provider=fake&error=access_denied"+
			"&error_description=The+user+declined+the+request", nil)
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

	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "access_denied",
		"the provider's error code must reach the user")
	assert.NotContains(t, w.Body.String(), "declined",
		"the provider's error description is attacker-controlled text and must not be shown")
}

// TestHandleCallback_ProviderErrorCodeIsSanitised pins that a
// provider error code is only shown when it is safe to put in a
// response body. The code arrives in the query string, so it is text
// the caller controls.
func TestHandleCallback_ProviderErrorCodeIsSanitised(t *testing.T) {
	am := newCallbackTestManager(t)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/auth/callback?state=test-state&provider=fake&error=%3Cscript%3Ealert(1)%3C/script%3E", nil)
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

	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.NotContains(t, w.Body.String(), "<script>",
		"a provider error code with markup in it must not be echoed")
}

// TestOAuthStateCookieValue_RoundTrips pins the shape of the state
// cookie: the provider and the token, and back again.
func TestOAuthStateCookieValue_RoundTrips(t *testing.T) {
	t.Parallel()

	value := oauthStateCookieValue("forgejo", "the-token")
	provider, state, ok := splitOAuthStateCookie(value)
	require.True(t, ok)
	assert.Equal(t, "forgejo", provider)
	assert.Equal(t, "the-token", state)

	// A cookie without the provider (an older version, or a forged
	// one) is not a usable state.
	_, _, ok = splitOAuthStateCookie("the-token")
	assert.False(t, ok, "a bare token is not a valid state cookie")

	_, _, ok = splitOAuthStateCookie(":the-token")
	assert.False(t, ok, "a state cookie without a provider is not valid")

	_, _, ok = splitOAuthStateCookie("forgejo:")
	assert.False(t, ok, "a state cookie without a token is not valid")
}

// TestSafeProviderErrorCode pins what may reach the response body.
func TestSafeProviderErrorCode(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"access_denied":         "access_denied",
		"invalid_scope":         "invalid_scope",
		"server_error":          "server_error",
		"":                      "",
		"has space":             "",
		"has<markup>":           "",
		"new\nline":             "",
		strings.Repeat("a", 65): "",
	}
	for in, want := range cases {
		assert.Equal(t, want, safeProviderErrorCode(in), "input %q", in)
	}
}
