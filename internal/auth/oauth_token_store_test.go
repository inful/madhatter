package auth

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHandleCallback_TokenStoreFailureIsLogged pins that a failure to
// store the OAuth token is logged and does not fail the login.
//
// The error used to be discarded outright
// (`_ = am.userService.StoreOAuthToken(...)`), so a lost refresh token
// was invisible: the session was issued anyway and nobody ever learned
// that the token was not stored.
func TestHandleCallback_TokenStoreFailureIsLogged(t *testing.T) {
	db := setupTestDB(t)
	encryptor, err := NewTokenEncryptor(false)
	require.NoError(t, err)
	providerFactory := NewProviderFactory(map[string]ProviderConfig{"fake": {}})
	userService := NewUserService(db.GetQueries(), encryptor)
	sessionManager := NewSessionManager(db.GetQueries(), 24*time.Hour)
	am := NewAuthManager(providerFactory, userService, sessionManager)
	am.RegisterProvider(NewFakeProviderWithUserStore(ProviderConfig{}, nil, nil))

	// Break the token store: the table the INSERT goes into is gone,
	// so the write fails for a reason the handler cannot ignore.
	_, err = db.ExecContext(context.Background(), "DROP TABLE oauth_tokens")
	require.NoError(t, err)

	// Capture slog output for the duration of the test.
	var logBuf strings.Builder
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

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
	w := httptest.NewRecorder()

	am.HandleCallback(w, req)

	// The login still succeeds: a token that could not be stored is
	// not a reason to refuse the session.
	require.Equal(t, http.StatusSeeOther, w.Code,
		"a failed token store must not fail the login; body: %s", w.Body.String())

	// But the failure is in the log, where the operator sees it.
	assert.Contains(t, logBuf.String(), "failed to store the OAuth token",
		"the token-store failure must be logged; log: %s", logBuf.String())
}
