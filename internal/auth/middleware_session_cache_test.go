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

// TestRequireAuth_ReusesTheValidatedSession pins that a request
// validates its session once.
//
// The web router is mounted under the API router, and chi runs the
// parent's middleware before a mounted sub-router's own. The parent
// installs OptionalAuth and the sub-router installs RequireAuth, so
// every logged-in page load asked the database the same question
// twice: the same SHA-256 of the same cookie, the same query.
//
// The two passes must end up with the same row — the second one
// reuses the first one's answer instead of reading it again.
func TestRequireAuth_ReusesTheValidatedSession(t *testing.T) {
	db := setupTestDB(t)

	ctx := context.Background()
	sm := NewSessionManager(db.GetQueries(), time.Hour)
	m := NewMiddleware(sm)

	user, err := db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         uuid.New().String(),
		Email:      "ann@corp.example",
		Name:       "Ann",
		Provider:   "fake",
		ProviderID: uuid.New().String(),
		IsAdmin:    sql.NullInt64{Int64: 0, Valid: true},
	})
	require.NoError(t, err)

	token, err := sm.CreateSession(ctx, user.ID)
	require.NoError(t, err)

	var optional, required *sqlc.GetSessionByTokenRow
	capture := func(dst **sqlc.GetSessionByTokenRow) func(http.Handler) http.Handler {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				user, _ := GetUserFromContext(r.Context())
				*dst = user
				next.ServeHTTP(w, r)
			})
		}
	}

	handler := m.RequireAuth(capture(&required)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))
	chain := m.OptionalAuth(capture(&optional)(handler))

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests", nil)
	sessionCookie := &http.Cookie{Name: sm.cookieName, Value: token, HttpOnly: true, SameSite: http.SameSiteLaxMode} //nolint:gosec // G124 false positive: the cookie carries the required attributes
	req.AddCookie(sessionCookie)
	rec := httptest.NewRecorder()

	chain.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, optional, "the optional pass must have authenticated the request")
	require.NotNil(t, required, "the required pass must have authenticated the request")
	assert.Same(t, optional, required,
		"the required pass must reuse the session the optional pass validated")
}

// TestRequireAuth_ABearerTokenIsNotASession pins that the cache does
// not turn a bearer token into a session.
//
// The web pages need a session cookie. A script with an API token is
// not a browser and must not reach them — the cache records how the
// request authenticated, and only a session may be reused.
func TestRequireAuth_ABearerTokenIsNotASession(t *testing.T) {
	db := setupTestDB(t)

	ctx := context.Background()
	sm := NewSessionManager(db.GetQueries(), time.Hour)
	m := NewMiddleware(sm)

	handler := m.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	chain := m.OptionalAuth(handler)

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests", nil)
	req.Header.Set("Authorization", "Bearer not-a-real-token")
	rec := httptest.NewRecorder()

	chain.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusSeeOther, rec.Code,
		"a request without a session cookie must be sent to the login page")
}
