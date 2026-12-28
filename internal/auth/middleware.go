package auth

import (
	"context"
	"net/http"
	"strings"

	"github.com/inful/madhatter/internal/database/sqlc"
)

// ContextKey is a custom type for context keys to avoid collisions.
type ContextKey string

const (
	UserContextKey ContextKey = "user"
	// AuthMethodContextKey holds how the request authenticated:
	// AuthMethodSession or AuthMethodBearer.
	AuthMethodContextKey ContextKey = "auth_method"
)

// The authentication methods the middleware reports.
const (
	// AuthMethodSession is a request that authenticated with the
	// session cookie.
	AuthMethodSession = "session"
	// AuthMethodBearer is a request that authenticated with an API
	// token in the Authorization header.
	AuthMethodBearer = "bearer"
)

// Middleware provides authentication middleware for HTTP handlers.
type Middleware struct {
	sessionManager *SessionManager
}

// validatedSessionKey is the context key under which the middleware
// caches the session it already validated.
//
// The web router is mounted under the API router, and chi runs the
// parent's middleware before a mounted sub-router's own. The parent
// installs OptionalAuth and the sub-router installs RequireAuth, so
// every logged-in page load validated the same cookie twice: two
// round trips to the database for one answer.
//
// The cache is the answer the first pass already has. It records the
// method too, so a bearer token is never mistaken for a session:
// RequireAuth accepts a session and nothing else.
type validatedSessionKey struct{}

// validatedSession is a session the middleware has already looked up.
type validatedSession struct {
	session *sqlc.GetSessionByTokenRow
	method  string
}

// cachedSession returns the session the optional pass validated, when
// it validated one for the session cookie.
func cachedSession(ctx context.Context) (*sqlc.GetSessionByTokenRow, bool) {
	cached, ok := ctx.Value(validatedSessionKey{}).(validatedSession)
	if !ok || cached.method != AuthMethodSession {
		return nil, false
	}
	return cached.session, true
}

// NewMiddleware creates a new authentication middleware.
func NewMiddleware(sessionManager *SessionManager) *Middleware {
	return &Middleware{
		sessionManager: sessionManager,
	}
}

// RequireAuth is middleware that requires authentication.
// It validates the session and adds user info to the context.
func (m *Middleware) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The optional pass may already have validated this cookie.
		// Its answer is reused: one lookup per request, not two.
		if session, ok := cachedSession(r.Context()); ok {
			ctx := context.WithValue(r.Context(), UserContextKey, session)
			ctx = context.WithValue(ctx, AuthMethodContextKey, AuthMethodSession)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		// Get session token from cookie
		token, err := m.sessionManager.GetSessionCookie(r)
		if err != nil {
			// No session cookie, redirect to login
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}

		// Validate session
		session, err := m.sessionManager.ValidateSession(r.Context(), token)
		if err != nil {
			// Invalid or expired session
			m.sessionManager.ClearSessionCookie(w, IsSecureRequest(r))
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}

		// Add user info to context
		ctx := context.WithValue(r.Context(), UserContextKey, session)
		ctx = context.WithValue(ctx, AuthMethodContextKey, AuthMethodSession)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireAdmin is middleware that requires admin privileges.
func (m *Middleware) RequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// First check authentication. The optional pass may already
		// have validated this cookie; its answer is reused.
		session, ok := cachedSession(r.Context())
		if !ok {
			token, err := m.sessionManager.GetSessionCookie(r)
			if err != nil {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
				return
			}

			session, err = m.sessionManager.ValidateSession(r.Context(), token)
			if err != nil {
				m.sessionManager.ClearSessionCookie(w, IsSecureRequest(r))
				http.Redirect(w, r, "/login", http.StatusSeeOther)
				return
			}
		}

		// Check admin status
		isAdmin := IsAdminSession(session)
		if !isAdmin {
			http.Error(w, "Admin access required", http.StatusForbidden)
			return
		}

		// Add user info to context
		ctx := context.WithValue(r.Context(), UserContextKey, session)
		ctx = context.WithValue(ctx, AuthMethodContextKey, AuthMethodSession)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// OptionalAuth is middleware that checks for authentication but doesn't require it.
// User info is added to context if available.
func (m *Middleware) OptionalAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if session, method, ok := m.authenticateOptional(r); ok {
			ctx := context.WithValue(r.Context(), UserContextKey, session)
			ctx = context.WithValue(ctx, AuthMethodContextKey, method)
			// The cache: a later RequireAuth on the same request
			// reuses this answer instead of asking the database
			// the same question again.
			ctx = context.WithValue(ctx, validatedSessionKey{}, validatedSession{
				session: session,
				method:  method,
			})
			r = r.WithContext(ctx)
		}
		next.ServeHTTP(w, r)
	})
}

// authenticateOptional resolves the caller: the session cookie first,
// the API token (bearer) second. It returns the session and the method
// that authenticated the request, so a handler can tell the two apart
// — the token endpoints accept a session and nothing else, or a
// leaked token could mint a replacement for itself.
func (m *Middleware) authenticateOptional(r *http.Request) (*sqlc.GetSessionByTokenRow, string, bool) {
	// Prefer cookie-based sessions for browser flows.
	if token, err := m.sessionManager.GetSessionCookie(r); err == nil {
		if session, err := m.sessionManager.ValidateSession(r.Context(), token); err == nil {
			return session, AuthMethodSession, true
		}
	}

	// Fall back to API token auth (Bearer) for API clients.
	bearer := strings.TrimSpace(r.Header.Get("Authorization"))
	if bearer == "" {
		return nil, "", false
	}

	const prefix = "Bearer "
	if !strings.HasPrefix(bearer, prefix) {
		return nil, "", false
	}

	apiToken := strings.TrimSpace(strings.TrimPrefix(bearer, prefix))
	if apiToken == "" {
		return nil, "", false
	}

	tokenHash := HashToken(apiToken)
	storedToken, err := m.sessionManager.db.GetAPITokenByHash(r.Context(), tokenHash)
	if err != nil {
		return nil, "", false
	}

	user, err := m.sessionManager.db.GetUserByID(r.Context(), storedToken.UserID)
	if err != nil {
		return nil, "", false
	}

	// The cookie path rejects a deactivated user (ValidateSession
	// checks is_active); the bearer path must do the same, or
	// deactivating someone leaves their API tokens working.
	if !user.IsActive.Valid || user.IsActive.Int64 == 0 {
		return nil, "", false
	}

	// Best-effort: update last used timestamp.
	_, _ = m.sessionManager.db.UpdateAPITokenLastUsed(r.Context(), storedToken.ID)

	// Populate the same context shape as session auth so existing handlers keep working.
	return &sqlc.GetSessionByTokenRow{
		UserID:  user.ID,
		Email:   user.Email,
		Name:    user.Name,
		IsAdmin: user.IsAdmin,
	}, AuthMethodBearer, true
}

// GetUserFromContext extracts user information from the request context.
func GetUserFromContext(ctx context.Context) (*sqlc.GetSessionByTokenRow, bool) {
	user, ok := ctx.Value(UserContextKey).(*sqlc.GetSessionByTokenRow)
	return user, ok
}

// AuthMethod returns how the request authenticated: AuthMethodSession,
// AuthMethodBearer, or the empty string when the request is
// unauthenticated.
//
// The two are not interchangeable. A session is a browser's own
// credential, guarded by the CSRF token; a bearer token is a secret
// that a script carries. The token endpoints accept a session only, so
// that a leaked token cannot mint a replacement for itself.
func AuthMethod(ctx context.Context) string {
	method, _ := ctx.Value(AuthMethodContextKey).(string)
	return method
}
