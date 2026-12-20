package auth

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestOptionalAuth_ReportsTheAuthMethod pins the difference between a
// session and a bearer token.
//
// The two used to fill the same context value, so a handler could not
// tell them apart: a leaked API token was indistinguishable from a
// browser session, and the token endpoints could not refuse it.
func TestOptionalAuth_ReportsTheAuthMethod(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()
	sessionManager := NewSessionManager(db.GetQueries(), 24*time.Hour)
	middleware := NewMiddleware(sessionManager)

	user, err := db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         uuid.New().String(),
		Email:      "method@example.com",
		Name:       "Method User",
		Provider:   "fake",
		ProviderID: uuid.New().String(),
		IsAdmin:    sql.NullInt64{Int64: 0, Valid: true},
	})
	require.NoError(t, err)

	sessionToken, err := sessionManager.CreateSession(ctx, user.ID)
	require.NoError(t, err)

	const apiToken = "srp_a-test-token" //nolint:gosec // G101 false positive: a test fixture, not a credential
	_, err = db.GetQueries().CreateAPIToken(ctx, sqlc.CreateAPITokenParams{
		ID:        uuid.New().String(),
		UserID:    user.ID,
		Name:      "test",
		TokenHash: HashToken(apiToken),
		IsActive:  sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)

	// The session cookie.
	sessionReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	sessionReq.AddCookie(&http.Cookie{Name: "session_token", Value: sessionToken, HttpOnly: true, SameSite: http.SameSiteLaxMode}) //nolint:gosec // G124 false positive: the cookie carries the required attributes
	assert.Equal(t, AuthMethodSession, authMethodFor(t, middleware, sessionReq))

	// The bearer token.
	bearerReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	bearerReq.Header.Set("Authorization", "Bearer "+apiToken)
	assert.Equal(t, AuthMethodBearer, authMethodFor(t, middleware, bearerReq))

	// No credential at all.
	anonReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	assert.Empty(t, authMethodFor(t, middleware, anonReq))
}

// TestAuthMethod_EmptyWithoutACredential pins the default: a context
// that never saw the middleware reports no method.
func TestAuthMethod_EmptyWithoutACredential(t *testing.T) {
	assert.Empty(t, AuthMethod(context.Background()))
}

// authMethodFor runs the OptionalAuth middleware over the request and
// returns the auth method it put in the request context.
func authMethodFor(t *testing.T, m *Middleware, r *http.Request) string {
	t.Helper()

	got := ""
	handler := m.OptionalAuth(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = AuthMethod(r.Context())
	}))
	handler.ServeHTTP(httptest.NewRecorder(), r)
	return got
}
