package web

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedLogoutUser creates an admin user and a session token for it.
// The session token is the value the browser holds in its
// session_token cookie.
func seedLogoutUser(t *testing.T, db *database.DB, sessionManager *auth.SessionManager) string {
	t.Helper()
	ctx := context.Background()
	userID := "logout-user-id"
	_, err := db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         userID,
		Email:      "logout@example.com",
		Name:       "Logout User",
		Provider:   "fake",
		ProviderID: userID,
		IsAdmin:    sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)
	session, err := sessionManager.CreateSession(ctx, userID)
	require.NoError(t, err)
	return session
}

// csrfCookieValue performs a GET against the handler and returns the
// CSRF cookie the middleware minted for it. The logout form needs
// this value: the double-submit pattern compares the form field with
// the cookie.
func csrfCookieValue(t *testing.T, h *Handler) string {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/help", nil)
	h.Router().ServeHTTP(rec, req)
	for _, c := range rec.Result().Cookies() {
		if c.Name == csrfCookieName {
			return c.Value
		}
	}
	t.Fatal("the CSRF middleware did not set a csrf cookie")
	return ""
}

// TestLogoutRoute_GETRejected pins that logout is a POST. The
// session cookie is SameSite=Lax, so a cross-site top-level GET
// carries it: with a GET logout, an attacker's page could log the
// victim out server-side with
// `window.location = "https://rota.example/auth/logout"`.
func TestLogoutRoute_GETRejected(t *testing.T) {
	db, cleanup := setupRouteAuditDB(t)
	defer cleanup()
	h, sessionManager := newRouteAuditHandler(t, db)
	session := seedLogoutUser(t, db, sessionManager)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/auth/logout", nil)
	//nolint:gosec // G124 false positive: test fixture cookie; Secure is not relevant
	req.AddCookie(&http.Cookie{Name: "session_token", Value: session})
	h.Router().ServeHTTP(rec, req)

	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code,
		"GET against the logout route must be rejected with 405, got %d", rec.Code)

	// The session must survive: a GET must not destroy it.
	_, err := sessionManager.ValidateSession(t.Context(), session)
	assert.NoError(t, err,
		"a GET against the logout route must not destroy the session")
}

// TestLogoutRoute_POSTDestroysSession is the happy path: a POST
// carrying the CSRF token logs the user out and destroys the session
// row.
func TestLogoutRoute_POSTDestroysSession(t *testing.T) {
	db, cleanup := setupRouteAuditDB(t)
	defer cleanup()
	h, sessionManager := newRouteAuditHandler(t, db)
	session := seedLogoutUser(t, db, sessionManager)

	token := csrfCookieValue(t, h)
	form := url.Values{csrfFormField: {token}}

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/logout", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	//nolint:gosec // G124 false positive: test fixture cookie; Secure is not relevant
	req.AddCookie(&http.Cookie{Name: "session_token", Value: session})
	//nolint:gosec // G124 false positive: test fixture cookie; Secure is not relevant
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: token})
	h.Router().ServeHTTP(rec, req)

	assert.Equal(t, http.StatusSeeOther, rec.Code,
		"POST against the logout route must redirect, got %d body %q", rec.Code, rec.Body.String())
	assert.Equal(t, "/login", rec.Header().Get("Location"))

	_, err := sessionManager.ValidateSession(t.Context(), session)
	assert.Error(t, err, "the session row must be destroyed by the logout")
}

// TestLogoutRoute_POSTWithoutCSRFTokenRejected is the raw-HTTP safety
// net: a POST that does not carry the CSRF token must not log the
// user out. This is the request a cross-site form on an attacker's
// page would produce.
func TestLogoutRoute_POSTWithoutCSRFTokenRejected(t *testing.T) {
	db, cleanup := setupRouteAuditDB(t)
	defer cleanup()
	h, sessionManager := newRouteAuditHandler(t, db)
	session := seedLogoutUser(t, db, sessionManager)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/logout", strings.NewReader(""))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	//nolint:gosec // G124 false positive: test fixture cookie; Secure is not relevant
	req.AddCookie(&http.Cookie{Name: "session_token", Value: session})
	h.Router().ServeHTTP(rec, req)

	assert.Equal(t, http.StatusForbidden, rec.Code,
		"a POST without the CSRF token must be refused, got %d", rec.Code)

	_, err := sessionManager.ValidateSession(t.Context(), session)
	assert.NoError(t, err, "the session must survive a refused logout")
}

// TestLogoutForm_CarriesTheCSRFToken pins the template half of the
// fix: the logout control is a POST form that carries the CSRF
// token, so the browser can log out and a cross-site page cannot.
func TestLogoutForm_CarriesTheCSRFToken(t *testing.T) {
	handler, err := NewHandler(&database.DB{}, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	//nolint:gosec // G101 false positive: test fixture token, not a real credential.
	const token = "logout-form-csrf-token"
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	//nolint:gosec // G124 false positive: test fixture cookie; Secure is not relevant.
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: token})
	rec := httptest.NewRecorder()
	rw := &requestWriter{ResponseWriter: rec, r: req}

	data := map[string]any{
		"Template": "dashboard",
		"User":     map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":  false,
	}
	require.NoError(t, handler.tmpl.ExecuteTemplate(rw, "dashboard.html", data))

	body := rec.Body.String()
	assert.Contains(t, body, `action="/auth/logout"`,
		"the logout control must be a form posting to /auth/logout")
	assert.Contains(t, body, `name="csrf_token" value="`+token+`"`,
		"the logout form must carry the CSRF token of the request being rendered")
	assert.NotContains(t, body, `href="/auth/logout"`,
		"the logout control must not be a link: a GET would carry the session cookie cross-site")
}
