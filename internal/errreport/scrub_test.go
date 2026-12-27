package errreport

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestScrubCredentials_KeepsTheTokenOutOfTheEvent pins that the
// credentials in a request never reach the tracker.
//
// The calendar feed carries the subscription token in its path and the
// unsubscribe link carries it in the query string. The request is
// attached to every event, so a 500 or a panic on either path copied a
// live credential into the tracker — a third-party system the app
// cannot audit or delete from.
func TestScrubCredentials_KeepsTheTokenOutOfTheEvent(t *testing.T) {
	cases := []struct {
		name       string
		target     string
		wantPath   string
		wantQuery  string
		wantHeader string
	}{
		{
			name:      "the feed token in the path",
			target:    "/calendar/secret-token-123/ics",
			wantPath:  "/calendar/redacted/ics",
			wantQuery: "",
		},
		{
			name:      "the api feed token in the path",
			target:    "/api/v1/calendar/secret-token-123/ics",
			wantPath:  "/api/v1/calendar/redacted/ics",
			wantQuery: "",
		},
		{
			name:      "the team feed token in the path",
			target:    "/calendar/secret-token-123/team.ics",
			wantPath:  "/calendar/redacted/team.ics",
			wantQuery: "",
		},
		{
			name:      "the unsubscribe token in the query",
			target:    "/unsubscribe?token=secret-token-123",
			wantPath:  "/unsubscribe",
			wantQuery: "",
		},
		{
			name:      "the oauth authorization code in the query",
			target:    "/auth/callback?code=secret-token-123&provider=gitlab",
			wantPath:  "/auth/callback",
			wantQuery: "provider=gitlab",
		},
		{
			name:      "the oauth state in the query",
			target:    "/auth/callback?code=secret-token-123&state=secret-token-123",
			wantPath:  "/auth/callback",
			wantQuery: "",
		},
		{
			name:      "a parameter that merely ends with a sensitive name",
			target:    "/leave/requests?zipcode=12345",
			wantPath:  "/leave/requests",
			wantQuery: "zipcode=12345",
		},
		{
			name:      "an ordinary page",
			target:    "/leave/requests?status=approved",
			wantPath:  "/leave/requests",
			wantQuery: "status=approved",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.target, nil)
			scrubbed := scrubCredentials(req)

			require.NotNil(t, scrubbed)
			assert.Equal(t, tc.wantPath, scrubbed.URL.Path)
			assert.Equal(t, tc.wantQuery, scrubbed.URL.RawQuery)
			assert.NotContains(t, scrubbed.URL.Path, "secret-token-123")
			assert.NotContains(t, scrubbed.URL.RawQuery, "secret-token-123")
		})
	}
}

// TestScrubCredentials_DropsTheAuthorizationHeader pins the header
// rule that was there first: the REST API authenticates with a bearer
// token, and that token must not sit in a tracker event.
func TestScrubCredentials_DropsTheAuthorizationHeader(t *testing.T) {
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/team", nil)
	req.Header.Set("Authorization", "Bearer secret-token-123")

	scrubbed := scrubCredentials(req)

	require.NotNil(t, scrubbed)
	assert.Empty(t, scrubbed.Header.Get("Authorization"))
}

// TestScrubCredentials_LeavesAPlainRequestAlone pins that the common
// request pays nothing: the request is only copied when there is
// something to scrub.
func TestScrubCredentials_LeavesAPlainRequestAlone(t *testing.T) {
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/leave/requests", nil)

	assert.Same(t, req, scrubCredentials(req))
}
