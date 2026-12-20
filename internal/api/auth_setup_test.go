package api

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newAuthSetupDB returns a fresh, file-backed test database. The
// auth-setup helpers exercise migrations and full DB lifecycle, so a
// temp directory (not :memory:) gives them a real file to back up
// against.
func newAuthSetupDB(t *testing.T) *database.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "auth-setup.db")
	db, err := database.New(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// TestSetupAuth_DevelopmentShortCircuit verifies that the wrapper
// dispatches to setupDevelopmentAuth when development=true.
func TestSetupAuth_DevelopmentShortCircuit(t *testing.T) {
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")
	db := newAuthSetupDB(t)

	authManager, middleware, sessionManager, err := setupAuth(db, true)
	require.NoError(t, err)
	require.NotNil(t, authManager)
	require.NotNil(t, middleware)
	require.NotNil(t, sessionManager)

	// The fake provider is registered by setupDevelopmentAuth.
	_, err = authManager.GetProvider("fake")
	assert.NoError(t, err, "fake provider must be registered in dev mode")
}

// TestSetupAuth_ProductionShortCircuit verifies that the wrapper
// dispatches to setupProductionAuth when development=false.
//
// In a fresh test environment no OAuth env vars are set, so
// setupProductionAuth returns a tuple of four nils and logs a
// "WARNING: Authentication disabled" message. That all-nil return
// is the documented contract — auth is wired but no-op.
func TestSetupAuth_ProductionShortCircuit(t *testing.T) {
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")
	// Make sure no provider env vars leak in from the host environment.
	for _, k := range []string{"FORGEJO_CLIENT_ID", "GITLAB_CLIENT_ID"} {
		t.Setenv(k, "")
	}

	db := newAuthSetupDB(t)
	authManager, middleware, sessionManager, err := setupAuth(db, false)
	require.NoError(t, err)
	assert.Nil(t, authManager, "auth disabled when no providers configured")
	assert.Nil(t, middleware)
	assert.Nil(t, sessionManager)
}

// TestSetupProductionAuth_NoEnvVars pins down the "no OAuth
// configured" path: the function must return a clean all-nil tuple
// so the server can boot without auth.
func TestSetupProductionAuth_NoEnvVars(t *testing.T) {
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")
	for _, k := range []string{"FORGEJO_CLIENT_ID", "GITLAB_CLIENT_ID"} {
		t.Setenv(k, "")
	}

	db := newAuthSetupDB(t)
	authManager, middleware, sessionManager, err := setupProductionAuth(db)
	require.NoError(t, err)
	assert.Nil(t, authManager)
	assert.Nil(t, middleware)
	assert.Nil(t, sessionManager)
}

// TestSetupProductionAuth_OneBrokenProviderKeepsTheWorkingOne is the
// regression test for the audit finding: a missing GITLAB_CLIENT_SECRET
// used to take FORGEJO_* down with it. The server then started with a
// nil auth manager — the dashboard, the rota and the team names were
// served to an anonymous visitor.
//
// The complete provider must survive, and the broken one must not be
// registered.
func TestSetupProductionAuth_OneBrokenProviderKeepsTheWorkingOne(t *testing.T) {
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")
	t.Setenv("FORGEJO_CLIENT_ID", "forgejo-id")
	t.Setenv("FORGEJO_CLIENT_SECRET", "forgejo-secret")
	t.Setenv("FORGEJO_REDIRECT_URL", "http://localhost:8080/auth/callback?provider=forgejo")
	// GitLab is configured but incomplete: the secret is missing.
	t.Setenv("GITLAB_CLIENT_ID", "gitlab-id")
	t.Setenv("GITLAB_CLIENT_SECRET", "")
	t.Setenv("GITLAB_REDIRECT_URL", "http://localhost:8080/auth/callback?provider=gitlab")

	db := newAuthSetupDB(t)
	authManager, middleware, sessionManager, err := setupProductionAuth(db)
	require.NoError(t, err)
	require.NotNil(t, authManager, "the working provider must keep authentication alive")
	require.NotNil(t, middleware)
	require.NotNil(t, sessionManager)

	_, err = authManager.GetProvider("forgejo")
	require.NoError(t, err, "the complete provider must be registered")
	_, err = authManager.GetProvider("gitlab")
	require.Error(t, err, "the incomplete provider must not be registered")
}

// TestNewServer_OneBrokenProviderKeepsTheDashboardClosed is the
// end-to-end proof of the finding: with a broken GitLab provider the
// server used to start with a nil auth manager, and GET / served the
// dashboard — the rota, the team names, the birthdays — to an
// anonymous visitor.
//
// With the working provider kept, the dashboard asks for a login
// again.
func TestNewServer_OneBrokenProviderKeepsTheDashboardClosed(t *testing.T) {
	t.Setenv("SESSION_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")
	t.Setenv("FORGEJO_CLIENT_ID", "forgejo-id")
	t.Setenv("FORGEJO_CLIENT_SECRET", "forgejo-secret")
	t.Setenv("FORGEJO_REDIRECT_URL", "http://localhost:8080/auth/callback?provider=forgejo")
	t.Setenv("GITLAB_CLIENT_ID", "gitlab-id")
	t.Setenv("GITLAB_CLIENT_SECRET", "")
	t.Setenv("GITLAB_REDIRECT_URL", "http://localhost:8080/auth/callback?provider=gitlab")

	db := newAuthSetupDB(t)
	// A member on the rota: the dashboard renders it, so an
	// anonymous visitor would see the team.
	_, err := db.AddTeamMember(context.Background(), "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	server, err := NewServer(db, false)
	require.NoError(t, err)
	require.NotNil(t, server)

	w := doJSONRequest(t, server, http.MethodGet, "/", nil, nil, nil)
	assert.NotEqual(t, http.StatusOK, w.Code,
		"the dashboard must not be served to an anonymous visitor")
	assert.Equal(t, http.StatusSeeOther, w.Code, "the dashboard must redirect to the login")
}

// TestSetupProductionAuth_NoUsableProviderRefusesToStart pins the
// other half: when every configured provider is broken, the server
// must refuse to start. Serving the rota to an anonymous visitor is
// worse than a failed boot.
func TestSetupProductionAuth_NoUsableProviderRefusesToStart(t *testing.T) {
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")
	t.Setenv("FORGEJO_CLIENT_ID", "forgejo-id")
	t.Setenv("FORGEJO_CLIENT_SECRET", "")
	t.Setenv("FORGEJO_REDIRECT_URL", "http://localhost:8080/auth/callback?provider=forgejo")
	t.Setenv("GITLAB_CLIENT_ID", "")

	db := newAuthSetupDB(t)
	authManager, middleware, sessionManager, err := setupProductionAuth(db)
	require.Error(t, err, "a broken-only configuration must refuse to start")
	assert.Nil(t, authManager)
	assert.Nil(t, middleware)
	assert.Nil(t, sessionManager)
}

// TestSetupProductionAuth_WithGitLabConfig verifies the happy path:
// a complete GITLAB_CLIENT_ID + secret + redirect configuration wires
// the auth components. We don't make any HTTP calls here — the
// GitLab provider has its own test coverage in internal/auth. This
// test only asserts that setupProductionAuth doesn't fail and that
// the provider registry has the expected entry.
func TestSetupProductionAuth_WithGitLabConfig(t *testing.T) {
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")
	t.Setenv("GITLAB_CLIENT_ID", "test-client-id")
	t.Setenv("GITLAB_CLIENT_SECRET", "test-client-secret")
	t.Setenv("GITLAB_REDIRECT_URL", "http://localhost:8080/auth/callback?provider=gitlab")

	db := newAuthSetupDB(t)
	authManager, middleware, sessionManager, err := setupProductionAuth(db)
	require.NoError(t, err)
	require.NotNil(t, authManager)
	require.NotNil(t, middleware)
	require.NotNil(t, sessionManager)

	// The factory must know about the GitLab provider; the factory's
	// Create should succeed.
	_, err = authManager.GetProvider("gitlab")
	assert.NoError(t, err)
}

// TestSetupProductionAuth_WithForgejoConfig is the Forgejo counterpart
// to the GitLab test.
func TestSetupProductionAuth_WithForgejoConfig(t *testing.T) {
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")
	t.Setenv("FORGEJO_CLIENT_ID", "test-client-id")
	t.Setenv("FORGEJO_CLIENT_SECRET", "test-client-secret")
	t.Setenv("FORGEJO_REDIRECT_URL", "http://localhost:8080/auth/callback?provider=forgejo")

	db := newAuthSetupDB(t)
	authManager, middleware, sessionManager, err := setupProductionAuth(db)
	require.NoError(t, err)
	require.NotNil(t, authManager)
	require.NotNil(t, middleware)
	require.NotNil(t, sessionManager)

	_, err = authManager.GetProvider("forgejo")
	assert.NoError(t, err)
}
