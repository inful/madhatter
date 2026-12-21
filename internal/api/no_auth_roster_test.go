package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestNewServer_NoOAuthProviderDoesNotPublishTheRoster pins the
// no-auth deployment contract end to end.
//
// A deployment with no OAuth provider configured still starts — that is
// a deliberate, tested contract (see TestSetupProductionAuth_NoEnvVars)
// — but nothing about the team may reach an anonymous visitor. The
// dashboard is the rota, the team names and the birthdays; the API
// operations carry the same data in JSON.
//
// The sibling case (a provider configured but broken) refuses to start
// for exactly this reason.
func TestNewServer_NoOAuthProviderDoesNotPublishTheRoster(t *testing.T) {
	t.Setenv("SESSION_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")
	// No provider is configured: the server starts without auth.
	for _, k := range []string{"FORGEJO_CLIENT_ID", "GITLAB_CLIENT_ID"} {
		t.Setenv(k, "")
	}

	db := newAuthSetupDB(t)
	_, err := db.AddTeamMember(context.Background(), "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	server, err := NewServer(db, false)
	require.NoError(t, err)
	require.Nil(t, server.authMiddleware, "the fixture must have no auth middleware")

	// The dashboard must not render the roster.
	w := doJSONRequest(t, server, http.MethodGet, "/", nil, nil, nil)
	assert.NotEqual(t, http.StatusOK, w.Code,
		"the dashboard must not be served without authentication")
	assert.NotContains(t, w.Body.String(), "Alice",
		"the roster must not reach an anonymous visitor")
	assert.NotContains(t, w.Body.String(), "alice@example.com",
		"the roster must not reach an anonymous visitor")

	// Neither must the API. Every operation refuses with 503 when no
	// auth is configured.
	for _, path := range []string{"/api/v1/team", "/api/v1/presence/today", "/api/v1/leave"} {
		w := doJSONRequest(t, server, http.MethodGet, path, nil, nil, nil)
		assert.Equal(t, http.StatusServiceUnavailable, w.Code,
			"%s must refuse without authentication", path)
		assert.NotContains(t, w.Body.String(), "Alice",
			"%s must not publish the roster", path)
		assert.NotContains(t, w.Body.String(), "alice@example.com",
			"%s must not publish the roster", path)
	}
}
