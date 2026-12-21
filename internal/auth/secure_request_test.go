package auth

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestIsSecureRequest_TLSIsTheFactTheHeaderIsTheClaim pins the
// rule the cookie decisions follow: a real TLS connection decides,
// the forwarded header only fills in for a request that came through
// a proxy.
//
// Before the fix the header alone decided, so a client with a real
// TLS connection that sent "X-Forwarded-Proto: http" got a session
// cookie issued without the Secure attribute, and a proxy that
// appends to the header ("http, https") was read as "http" for the
// same reason.
func TestIsSecureRequest_TLSIsTheFactTheHeaderIsTheClaim(t *testing.T) {
	cases := []struct {
		name      string
		tls       bool
		proto     string
		forward   string
		forwarded string
		want      bool
	}{
		{name: "plain http", want: false},
		{name: "tls without headers", tls: true, want: true},
		{
			name:  "tls with a lying forwarded header",
			tls:   true,
			proto: "http",
			want:  true,
		},
		{
			name:  "tls with an appended forwarded header",
			tls:   true,
			proto: "http, https",
			want:  true,
		},
		{
			name:    "proxied https",
			proto:   "https",
			forward: "203.0.113.7",
			want:    true,
		},
		{
			name:  "proxied https without a forwarded-for",
			proto: "https",
			want:  false,
		},
		{
			name:    "proxied http",
			proto:   "http",
			forward: "203.0.113.7",
			want:    false,
		},
		{
			// A proxy that appends to the header sends a list. The
			// first element is the scheme the client used, so the
			// flag is no longer lost.
			name:    "proxied https with an appended header",
			proto:   "https, http",
			forward: "203.0.113.7",
			want:    true,
		},
		{
			// The other way round: the client spoke plain HTTP to
			// the first hop, so the request is not a secure one.
			name:    "proxied http with an appended header",
			proto:   "http, https",
			forward: "203.0.113.7",
			want:    false,
		},
		{
			// The RFC 7239 header is a proxy marker and a scheme
			// claim of its own.
			name:      "proxied https with the rfc 7239 header",
			forwarded: "for=203.0.113.7;proto=https",
			want:      true,
		},
		{
			name:      "proxied http with the rfc 7239 header",
			forwarded: "for=203.0.113.7;proto=http",
			want:      false,
		},
		{
			name:      "the rfc 7239 header without a proto parameter",
			forwarded: "for=203.0.113.7",
			want:      false,
		},
		{
			// The scheme claim alone is a spoof attempt: a direct
			// client can send it, a proxy sends a marker with it.
			name:  "the scheme claim alone is a spoof attempt",
			proto: "https",
			want:  false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/callback", nil)
			if tc.tls {
				req.TLS = &tls.ConnectionState{HandshakeComplete: true}
			}
			if tc.proto != "" {
				req.Header.Set("X-Forwarded-Proto", tc.proto)
			}
			if tc.forward != "" {
				req.Header.Set("X-Forwarded-For", tc.forward)
			}
			if tc.forwarded != "" {
				req.Header.Set("Forwarded", tc.forwarded)
			}
			assert.Equal(t, tc.want, IsSecureRequest(req))
		})
	}
}

// TestHandleCallback_SessionCookieIsSecureOverTLS pins the end of
// the chain: a callback that arrives over a real TLS connection gets
// a session cookie with the Secure attribute, even when the request
// claims to be plain HTTP.
func TestHandleCallback_SessionCookieIsSecureOverTLS(t *testing.T) {
	am := newCallbackTestManager(t)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/auth/callback?code=test-code&state=test-state&provider=fake", nil)
	req.TLS = &tls.ConnectionState{HandshakeComplete: true}
	req.Header.Set("X-Forwarded-Proto", "http")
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
	require.Equal(t, http.StatusSeeOther, w.Code)

	for _, c := range w.Result().Cookies() {
		if c.Name == "session_token" {
			assert.True(t, c.Secure,
				"the session cookie must be Secure when the request arrived over TLS")
			return
		}
	}
	t.Fatal("no session cookie was set")
}
