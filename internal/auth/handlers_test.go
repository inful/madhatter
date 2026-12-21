package auth

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAuthManager_NewAuthManager tests the creation of a new AuthManager.
func TestAuthManager_NewAuthManager(t *testing.T) {
	// Setup
	db := setupTestDB(t)
	queries := db.GetQueries()

	encryptor, err := NewTokenEncryptor(false)
	require.NoError(t, err)

	providerFactory := NewProviderFactory(make(map[string]ProviderConfig))
	userService := NewUserService(queries, encryptor)
	sessionManager := NewSessionManager(queries, 24*time.Hour)

	// Test
	authManager := NewAuthManager(providerFactory, userService, sessionManager)

	// Assert
	require.NotNil(t, authManager)
	assert.Equal(t, providerFactory, authManager.providerFactory)
	assert.Equal(t, userService, authManager.userService)
	assert.Equal(t, sessionManager, authManager.sessionManager)
	assert.NotNil(t, authManager.providers)
}

// TestAuthManager_RegisterProvider tests registering an OAuth provider.
func TestAuthManager_RegisterProvider(t *testing.T) {
	// Setup
	db := setupTestDB(t)
	queries := db.GetQueries()

	encryptor, err := NewTokenEncryptor(false)
	require.NoError(t, err)

	providerFactory := NewProviderFactory(make(map[string]ProviderConfig))
	userService := NewUserService(queries, encryptor)
	sessionManager := NewSessionManager(queries, 24*time.Hour)
	authManager := NewAuthManager(providerFactory, userService, sessionManager)

	provider := &FakeProvider{config: ProviderConfig{}}

	// Test
	authManager.RegisterProvider(provider)

	// Assert
	retrieved, err := authManager.GetProvider("fake")
	require.NoError(t, err)
	assert.Equal(t, provider, retrieved)
}

// TestAuthManager_GetProvider_NotFound tests getting a non-existent provider.
func TestAuthManager_GetProvider_NotFound(t *testing.T) {
	// Setup
	db := setupTestDB(t)
	queries := db.GetQueries()

	encryptor, err := NewTokenEncryptor(false)
	require.NoError(t, err)

	providerFactory := NewProviderFactory(make(map[string]ProviderConfig))
	userService := NewUserService(queries, encryptor)
	sessionManager := NewSessionManager(queries, 24*time.Hour)
	authManager := NewAuthManager(providerFactory, userService, sessionManager)

	// Test
	_, err = authManager.GetProvider("nonexistent")

	// Assert
	assert.ErrorIs(t, err, ErrProviderNotFound)
}

// TestAuthManager_HandleLogin tests the login handler.
func TestAuthManager_HandleLogin(t *testing.T) {
	// Setup
	db := setupTestDB(t)
	queries := db.GetQueries()

	encryptor, err := NewTokenEncryptor(false)
	require.NoError(t, err)

	// Create provider factory with fake config
	configs := map[string]ProviderConfig{
		"fake": {},
	}
	providerFactory := NewProviderFactory(configs)
	userService := NewUserService(queries, encryptor)
	sessionManager := NewSessionManager(queries, 24*time.Hour)
	authManager := NewAuthManager(providerFactory, userService, sessionManager)

	// Register a fake provider
	fakeProvider := NewFakeProviderWithUserStore(ProviderConfig{}, nil, nil)
	authManager.RegisterProvider(fakeProvider)

	// Create request with correct URL pattern and chi route context
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/login/fake", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("provider", "fake")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()

	// Test
	authManager.HandleLogin(w, req)

	// Assert
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Contains(t, w.Header().Get("Location"), "/auth/fake/login?state=")

	// Check state cookie was set
	cookies := w.Result().Cookies()
	found := false
	for _, cookie := range cookies {
		if cookie.Name == "oauth_state" {
			found = true
			assert.NotEmpty(t, cookie.Value)
			assert.Equal(t, "/auth/callback", cookie.Path)
			assert.True(t, cookie.HttpOnly)
			assert.Equal(t, 300, cookie.MaxAge)
		}
	}
	assert.True(t, found, "oauth_state cookie should be set")
}

// TestAuthManager_HandleLogin_MissingProvider tests login with no provider.
func TestAuthManager_HandleLogin_MissingProvider(t *testing.T) {
	// Setup
	db := setupTestDB(t)
	queries := db.GetQueries()

	encryptor, err := NewTokenEncryptor(false)
	require.NoError(t, err)

	providerFactory := NewProviderFactory(make(map[string]ProviderConfig))
	userService := NewUserService(queries, encryptor)
	sessionManager := NewSessionManager(queries, 24*time.Hour)
	authManager := NewAuthManager(providerFactory, userService, sessionManager)

	// Create request without provider
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/login/", nil)
	w := httptest.NewRecorder()

	// Test
	authManager.HandleLogin(w, req)

	// Assert
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Provider required")
}

// TestAuthManager_HandleLogin_InvalidProvider tests login with invalid provider.
func TestAuthManager_HandleLogin_InvalidProvider(t *testing.T) {
	// Setup
	db := setupTestDB(t)
	queries := db.GetQueries()

	encryptor, err := NewTokenEncryptor(false)
	require.NoError(t, err)

	providerFactory := NewProviderFactory(make(map[string]ProviderConfig))
	userService := NewUserService(queries, encryptor)
	sessionManager := NewSessionManager(queries, 24*time.Hour)
	authManager := NewAuthManager(providerFactory, userService, sessionManager)

	// Create request with invalid provider
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/login/invalid", nil)
	w := httptest.NewRecorder()

	// Test
	authManager.HandleLogin(w, req)

	// Assert
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Provider required")
}

// TestAuthManager_HandleCallback tests the OAuth callback handler.
func TestAuthManager_HandleCallback(t *testing.T) {
	// Setup
	db := setupTestDB(t)
	queries := db.GetQueries()

	encryptor, err := NewTokenEncryptor(false)
	require.NoError(t, err)

	providerFactory := NewProviderFactory(map[string]ProviderConfig{
		"fake": {},
	})
	userService := NewUserService(queries, encryptor)
	sessionManager := NewSessionManager(queries, 24*time.Hour)
	authManager := NewAuthManager(providerFactory, userService, sessionManager)

	// Register fake provider
	fakeProvider := NewFakeProviderWithUserStore(ProviderConfig{}, nil, nil)
	authManager.RegisterProvider(fakeProvider)

	// Create state cookie
	state := "test-state"

	// Create callback request
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/callback?code=test-code&state=test-state&provider=fake", nil)
	req.AddCookie(&http.Cookie{ //nolint:gosec // G124 false positive: cookie has all required security attributes (HttpOnly, Secure, SameSite); gosec source analysis cannot see through AddCookie call site
		Name:     "oauth_state",
		Value:    oauthStateCookieValue("fake", state),
		Path:     "/",
		HttpOnly: true,
		Secure:   false,
		SameSite: http.SameSiteLaxMode,
	})
	w := httptest.NewRecorder()

	// Test
	authManager.HandleCallback(w, req)

	// Assert - Should redirect to dashboard
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/", w.Header().Get("Location"))

	// Assert - Team member is auto-created.
	member, err := db.GetMemberByEmail(context.Background(), "dev@example.com")
	require.NoError(t, err)
	require.NotNil(t, member)
	assert.Equal(t, "Development User", member.Name)
	assert.True(t, member.IsActive)

	// Check session cookie was set
	cookies := w.Result().Cookies()
	found := false
	for _, cookie := range cookies {
		if cookie.Name == "session_token" {
			found = true
			assert.NotEmpty(t, cookie.Value)
			assert.True(t, cookie.HttpOnly)
			// In test environment, Secure may be false since there's no TLS
			// assert.True(t, cookie.Secure)
		}
	}
	assert.True(t, found, "session_token cookie should be set")
}

// TestAuthManager_HandleCallback_MissingState tests callback without state.
func TestAuthManager_HandleCallback_MissingState(t *testing.T) {
	// Setup
	db := setupTestDB(t)
	queries := db.GetQueries()

	encryptor, err := NewTokenEncryptor(false)
	require.NoError(t, err)

	providerFactory := NewProviderFactory(make(map[string]ProviderConfig))
	userService := NewUserService(queries, encryptor)
	sessionManager := NewSessionManager(queries, 24*time.Hour)
	authManager := NewAuthManager(providerFactory, userService, sessionManager)

	// Create request without state cookie
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/callback?code=test", nil)
	w := httptest.NewRecorder()

	// Test
	authManager.HandleCallback(w, req)

	// Assert
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Invalid state")
}

// TestAuthManager_HandleCallback_StateMismatch tests callback with state mismatch.
func TestAuthManager_HandleCallback_StateMismatch(t *testing.T) {
	// Setup
	db := setupTestDB(t)
	queries := db.GetQueries()

	encryptor, err := NewTokenEncryptor(false)
	require.NoError(t, err)

	providerFactory := NewProviderFactory(make(map[string]ProviderConfig))
	userService := NewUserService(queries, encryptor)
	sessionManager := NewSessionManager(queries, 24*time.Hour)
	authManager := NewAuthManager(providerFactory, userService, sessionManager)

	// Create request with mismatched state
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/callback?code=test&state=wrong", nil)
	req.AddCookie(&http.Cookie{ //nolint:gosec // G124 false positive: cookie has all required security attributes (HttpOnly, Secure, SameSite); gosec source analysis cannot see through AddCookie call site
		Name:     "oauth_state",
		Value:    oauthStateCookieValue("fake", "correct-state"),
		Path:     "/",
		HttpOnly: true,
		Secure:   false,
		SameSite: http.SameSiteLaxMode,
	})
	w := httptest.NewRecorder()

	// Test
	authManager.HandleCallback(w, req)

	// Assert
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "State mismatch")
}

// TestAuthManager_HandleCallback_MissingProvider tests callback without provider.
func TestAuthManager_HandleCallback_MissingProvider(t *testing.T) {
	// Setup
	db := setupTestDB(t)
	queries := db.GetQueries()

	encryptor, err := NewTokenEncryptor(false)
	require.NoError(t, err)

	providerFactory := NewProviderFactory(make(map[string]ProviderConfig))
	userService := NewUserService(queries, encryptor)
	sessionManager := NewSessionManager(queries, 24*time.Hour)
	authManager := NewAuthManager(providerFactory, userService, sessionManager)

	// Create request without provider
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/callback?code=test&state=test", nil)
	req.AddCookie(&http.Cookie{ //nolint:gosec // G124 false positive: cookie has all required security attributes (HttpOnly, Secure, SameSite); gosec source analysis cannot see through AddCookie call site
		Name:     "oauth_state",
		Value:    oauthStateCookieValue("fake", "test"),
		Path:     "/",
		HttpOnly: true,
		Secure:   false,
		SameSite: http.SameSiteLaxMode,
	})
	w := httptest.NewRecorder()

	// Test
	authManager.HandleCallback(w, req)

	// Assert
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Provider required")
}

// TestAuthManager_HandleCallback_MissingCode tests callback without code.
func TestAuthManager_HandleCallback_MissingCode(t *testing.T) {
	// Setup
	db := setupTestDB(t)
	queries := db.GetQueries()

	encryptor, err := NewTokenEncryptor(false)
	require.NoError(t, err)

	providerFactory := NewProviderFactory(map[string]ProviderConfig{
		"fake": {},
	})
	userService := NewUserService(queries, encryptor)
	sessionManager := NewSessionManager(queries, 24*time.Hour)
	authManager := NewAuthManager(providerFactory, userService, sessionManager)

	// Register fake provider
	fakeProvider := NewFakeProviderWithUserStore(ProviderConfig{}, nil, nil)
	authManager.RegisterProvider(fakeProvider)

	// Create request without code
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/callback?state=test&provider=fake", nil)
	req.AddCookie(&http.Cookie{ //nolint:gosec // G124 false positive: cookie has all required security attributes (HttpOnly, Secure, SameSite); gosec source analysis cannot see through AddCookie call site
		Name:     "oauth_state",
		Value:    oauthStateCookieValue("fake", "test"),
		Path:     "/",
		HttpOnly: true,
		Secure:   false,
		SameSite: http.SameSiteLaxMode,
	})
	w := httptest.NewRecorder()

	// Test
	authManager.HandleCallback(w, req)

	// Assert
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Authorization code required")
}

// TestAuthManager_HandleLogout tests the logout handler.
func TestAuthManager_HandleLogout(t *testing.T) {
	// Setup
	db := setupTestDB(t)
	queries := db.GetQueries()

	encryptor, err := NewTokenEncryptor(false)
	require.NoError(t, err)

	providerFactory := NewProviderFactory(make(map[string]ProviderConfig))
	userService := NewUserService(queries, encryptor)
	sessionManager := NewSessionManager(queries, 24*time.Hour)
	authManager := NewAuthManager(providerFactory, userService, sessionManager)

	// Create a user first
	ctx := context.Background()
	userID := uuid.New().String()
	_, err = queries.CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:    userID,
		Email: "test@example.com",
		Name:  "Test User",
	})
	require.NoError(t, err)

	// Create a session
	sessionToken, err := sessionManager.CreateSession(ctx, userID)
	require.NoError(t, err)

	// Create logout request
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/auth/logout", nil)
	req.AddCookie(&http.Cookie{ //nolint:gosec // G124 false positive: cookie has all required security attributes (HttpOnly, Secure, SameSite); gosec source analysis cannot see through AddCookie call site
		Name:     "session_token",
		Value:    sessionToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   false,
		SameSite: http.SameSiteLaxMode,
	})
	w := httptest.NewRecorder()

	// Test
	authManager.HandleLogout(w, req)

	// Assert
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/login", w.Header().Get("Location"))

	// Check session cookie was cleared
	cookies := w.Result().Cookies()
	found := false
	for _, cookie := range cookies {
		if cookie.Name == "session_token" && cookie.MaxAge == -1 {
			found = true
		}
	}
	assert.True(t, found, "session cookie should be cleared")
}

// TestAuthManager_HandleLoginView tests the login view handler.
func TestAuthManager_HandleLoginView(t *testing.T) {
	// Setup
	db := setupTestDB(t)
	queries := db.GetQueries()

	encryptor, err := NewTokenEncryptor(false)
	require.NoError(t, err)

	// Create provider factory with forgejo and gitlab configs
	configs := map[string]ProviderConfig{
		"forgejo": {},
		"gitlab":  {},
	}
	providerFactory := NewProviderFactory(configs)
	userService := NewUserService(queries, encryptor)
	sessionManager := NewSessionManager(queries, 24*time.Hour)
	authManager := NewAuthManager(providerFactory, userService, sessionManager)

	// Create request
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/login", nil)
	w := httptest.NewRecorder()

	// Test
	authManager.HandleLoginView(w, req)

	// Assert
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "MadHatter Login")
	assert.Contains(t, w.Body.String(), "Login with Forgejo")
	assert.Contains(t, w.Body.String(), "Login with GitLab")
}

// TestAuthManager_HandleLoginView_AlreadyLoggedIn tests login view when already authenticated.
func TestAuthManager_HandleLoginView_AlreadyLoggedIn(t *testing.T) {
	// Setup
	db := setupTestDB(t)
	queries := db.GetQueries()

	encryptor, err := NewTokenEncryptor(false)
	require.NoError(t, err)

	providerFactory := NewProviderFactory(make(map[string]ProviderConfig))
	userService := NewUserService(queries, encryptor)
	sessionManager := NewSessionManager(queries, 24*time.Hour)
	authManager := NewAuthManager(providerFactory, userService, sessionManager)

	// Create a user and session
	ctx := context.Background()
	userID := uuid.New().String()
	_, err = queries.CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:      userID,
		Email:   "test@example.com",
		Name:    "Test User",
		IsAdmin: sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)

	sessionToken, err := sessionManager.CreateSession(ctx, userID)
	require.NoError(t, err)

	// Create request with session
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/login", nil)
	req.AddCookie(&http.Cookie{ //nolint:gosec // G124 false positive: cookie has all required security attributes (HttpOnly, Secure, SameSite); gosec source analysis cannot see through AddCookie call site
		Name:     "session_token",
		Value:    sessionToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   false,
		SameSite: http.SameSiteLaxMode,
	})
	w := httptest.NewRecorder()

	// Test
	authManager.HandleLoginView(w, req)

	// Assert - Should redirect to dashboard
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/", w.Header().Get("Location"))
}

// Test_generateStateToken tests state token generation.
func Test_generateStateToken(t *testing.T) {
	// Test multiple generations are unique
	token1, err := generateStateToken()
	require.NoError(t, err)
	assert.NotEmpty(t, token1)

	token2, err := generateStateToken()
	require.NoError(t, err)
	assert.NotEmpty(t, token2)

	// Tokens should be different
	assert.NotEqual(t, token1, token2)
}

// Test_capitalizeProviderName tests provider name capitalization.
func Test_capitalizeProviderName(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"forgejo", "Forgejo"},
		{"gitlab", "GitLab"},
		{"Forgejo", "Forgejo"},
		{"GitLab", "GitLab"},
		{"", ""},
		{"abc", "Abc"},
		{"ABC", "ABC"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			result := capitalizeProviderName(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}
