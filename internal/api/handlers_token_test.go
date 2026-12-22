package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/ratelimit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// expirySlack is how much slack the expiry comparison gets: the
// reported value is truncated to the second.
const expirySlack = 2 * time.Second

// twoHoursEast is a fixed zone two hours east of Greenwich.
const twoHoursEast = 2 * 60 * 60

// TestFormatNullableTime_ReportsTheUTCInstant pins that a timestamp
// is reported as the UTC instant.
//
// The value was the server's local wall clock with a "Z" bolted on, so
// on a deployment east of Greenwich the reported expiry was an hour
// late: a client that refreshed at expires_at - 5min got a 403 an
// hour before the token really died.
func TestFormatNullableTime_ReportsTheUTCInstant(t *testing.T) {
	got := formatNullableTime(sql.NullTime{
		Time:  time.Date(2026, time.January, 21, 12, 0, 0, 0, time.FixedZone("UTC+2", twoHoursEast)),
		Valid: true,
	})

	assert.Equal(t, "2026-01-21T10:00:00Z", got,
		"a timestamp must be reported as the UTC instant")
}

// TestGenerateAPIToken_ExpiresAtIsTheUTCInstant pins that a minted
// token reports the instant it really dies at.
func TestGenerateAPIToken_ExpiresAtIsTheUTCInstant(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	sessionToken := sessionTokenFor(t, server, "expiry@example.com", false)
	cookie := &http.Cookie{Name: "session_token", Value: sessionToken, Path: "/", HttpOnly: true, Secure: false, SameSite: http.SameSiteLaxMode} //nolint:gosec // G124 false positive: cookie has all required security attributes

	w := doJSONRequest(t, server, http.MethodPost, "/api/v1/tokens/generate",
		map[string]any{"name": "script", "expiry_days": 1}, nil, []*http.Cookie{cookie})
	require.Equal(t, http.StatusOK, w.Code, "body %q", w.Body.String())

	var body GenerateAPITokenOutput
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body.Body))

	got, err := time.Parse("2006-01-02T15:04:05Z", body.Body.ExpiresAt)
	require.NoError(t, err, "the expiry must be an ISO 8601 instant")

	assert.WithinDuration(t, time.Now().UTC().AddDate(0, 0, 1), got, expirySlack,
		"the reported expiry must be the UTC instant, not the local clock tagged Z")
}

// TestAPITokenEndpoints_RefuseABearerToken pins the rule that makes
// revoking a token worth something: a bearer token cannot mint a
// replacement for itself.
//
// The bearer path of the auth middleware filled the same context value
// as the session path, so the token endpoints could not tell the two
// apart — a leaked token minted a fresh one on every call, and
// revoking the leaked token lost the race.
func TestAPITokenEndpoints_RefuseABearerToken(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	sessionToken := sessionTokenFor(t, server, "token-user@example.com", false)
	sessionCookie := &http.Cookie{Name: "session_token", Value: sessionToken, Path: "/", HttpOnly: true, Secure: false, SameSite: http.SameSiteLaxMode} //nolint:gosec // G124 false positive: cookie has all required security attributes

	// The session mints the first token.
	bearer := generateBearerToken(t, server, sessionCookie, "first")
	require.NotEmpty(t, bearer)

	user, err := server.db.GetQueries().GetUserByEmail(ctx, "token-user@example.com")
	require.NoError(t, err)
	tokens, err := server.db.GetQueries().GetAPITokensByUser(ctx, user.ID)
	require.NoError(t, err)
	require.Len(t, tokens, 1)
	tokenID := tokens[0].ID

	// The bearer token must not mint a second one.
	w := doJSONRequest(t, server, http.MethodPost, "/api/v1/tokens/generate",
		map[string]any{"name": "second"},
		map[string]string{"Authorization": "Bearer " + bearer}, nil)
	require.Equal(t, http.StatusForbidden, w.Code,
		"a bearer token must not be able to mint a replacement (body %q)", w.Body.String())

	// It must not list the tokens either.
	w = doJSONRequest(t, server, http.MethodGet, "/api/v1/tokens", nil,
		map[string]string{"Authorization": "Bearer " + bearer}, nil)
	require.Equal(t, http.StatusForbidden, w.Code,
		"a bearer token must not be able to list the tokens (body %q)", w.Body.String())

	// And it must not revoke them — that is the admin's job, from a
	// session.
	w = doJSONRequest(t, server, http.MethodDelete, "/api/v1/tokens/"+tokenID, nil,
		map[string]string{"Authorization": "Bearer " + bearer}, nil)
	require.Equal(t, http.StatusForbidden, w.Code,
		"a bearer token must not be able to revoke a token (body %q)", w.Body.String())

	// Nothing was written and nothing was deleted.
	tokens, err = server.db.GetQueries().GetAPITokensByUser(ctx, user.ID)
	require.NoError(t, err)
	assert.Len(t, tokens, 1, "the bearer call must not mint or remove a token")
}

// TestTokenRateLimit_KeysOnTheUser pins the bucket key of the token
// endpoints.
//
// The bucket used to be keyed on the socket peer, and the app runs
// behind the TLS-terminating proxy it documents — so every request
// arrived from the proxy's address and one burst of token mints locked
// out the whole team. Each user has their own bucket.
func TestTokenRateLimit_KeysOnTheUser(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	// A small bucket, so the test does not have to mint 30 tokens.
	server.tokenRateLimit = ratelimit.New(2, 0)

	sessionToken := sessionTokenFor(t, server, "limit-a@example.com", false)
	cookie := &http.Cookie{Name: "session_token", Value: sessionToken, Path: "/", HttpOnly: true, Secure: false, SameSite: http.SameSiteLaxMode} //nolint:gosec // G124 false positive: cookie has all required security attributes

	for range 2 {
		w := doJSONRequest(t, server, http.MethodPost, "/api/v1/tokens/generate",
			map[string]any{"name": "a"}, nil, []*http.Cookie{cookie})
		require.Equal(t, http.StatusOK, w.Code, "the first two mints must pass (body %q)", w.Body.String())
	}

	// The third one is over the limit.
	w := doJSONRequest(t, server, http.MethodPost, "/api/v1/tokens/generate",
		map[string]any{"name": "a"}, nil, []*http.Cookie{cookie})
	require.Equal(t, http.StatusTooManyRequests, w.Code,
		"the third mint from the same user must be refused (body %q)", w.Body.String())

	// Another user has their own bucket — even from the same address.
	otherToken := sessionTokenFor(t, server, "limit-b@example.com", false)
	otherCookie := &http.Cookie{Name: "session_token", Value: otherToken, Path: "/", HttpOnly: true, Secure: false, SameSite: http.SameSiteLaxMode} //nolint:gosec // G124 false positive: cookie has all required security attributes
	w = doJSONRequest(t, server, http.MethodPost, "/api/v1/tokens/generate",
		map[string]any{"name": "b"}, nil, []*http.Cookie{otherCookie})
	assert.Equal(t, http.StatusOK, w.Code,
		"another user must have their own bucket (body %q)", w.Body.String())
}

// TestAPITokenEndpoints_AcceptASession is the other half: the session
// path keeps working. The endpoints are session-only, so a browser
// that is logged in can still manage its tokens.
func TestAPITokenEndpoints_AcceptASession(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	sessionToken := sessionTokenFor(t, server, "session-user@example.com", false)
	sessionCookie := &http.Cookie{Name: "session_token", Value: sessionToken, Path: "/", HttpOnly: true, Secure: false, SameSite: http.SameSiteLaxMode} //nolint:gosec // G124 false positive: cookie has all required security attributes

	w := doJSONRequest(t, server, http.MethodPost, "/api/v1/tokens/generate",
		map[string]any{"name": "from-session"}, nil, []*http.Cookie{sessionCookie})
	require.Equal(t, http.StatusOK, w.Code, "a session may mint a token (body %q)", w.Body.String())

	w = doJSONRequest(t, server, http.MethodGet, "/api/v1/tokens", nil, nil, []*http.Cookie{sessionCookie})
	require.Equal(t, http.StatusOK, w.Code, "a session may list its tokens (body %q)", w.Body.String())
}
