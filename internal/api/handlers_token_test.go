package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
