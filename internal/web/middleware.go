package web

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/errreport"
)

// mustGetUser returns the authenticated user from the context.
// It panics if no user is present, which means a route was reached without
// going through safeRequireAuth middleware — a programming error.
//
// The panic stays a panic: it is the tripwire that catches a
// mis-wired route before it can serve a page with no user in it. The
// panic value carries a message the recovery middleware is allowed to
// show the client (errreport.Diagnosable), so the response says the
// route is missing its middleware instead of being a bare 500.
func mustGetUser(ctx context.Context) *sqlc.GetSessionByTokenRow {
	user, ok := auth.GetUserFromContext(ctx)
	if !ok {
		panic(missingAuthMiddlewareError{route: routePattern(ctx)})
	}

	return user
}

// missingAuthMiddlewareError is the panic value mustGetUser raises. It
// names the route, so the operator sees which route lost its
// middleware.
type missingAuthMiddlewareError struct {
	route string
}

// The panic value must stay a Diagnosable: that is what lets the
// recovery middleware show its message instead of a bare 500.
var _ errreport.Diagnosable = missingAuthMiddlewareError{}

// Error implements the error interface. It names the route when the
// request context carries one.
func (e missingAuthMiddlewareError) Error() string {
	if e.route == "" {
		return "mustGetUser: no authenticated user in context — the route is missing its safeRequireAuth middleware"
	}
	return "mustGetUser: no authenticated user in context — " + e.route +
		" is missing its safeRequireAuth middleware"
}

// PublicMessage implements errreport.Diagnosable: the message the
// client gets when the recovery middleware turns the panic into a
// response. The route pattern is a registered route, not request
// data, so naming it helps without leaking anything.
func (e missingAuthMiddlewareError) PublicMessage() string {
	if e.route == "" {
		return "This route is missing its authentication middleware. It is a server misconfiguration, not a problem with your request."
	}
	return "This route (" + e.route + ") is missing its authentication middleware. " +
		"It is a server misconfiguration, not a problem with your request."
}

// routePattern returns the chi route pattern the request matched, or
// the empty string when the context does not carry one. The pattern
// is the registered route ("/leave/{id}/edit"), not the requested
// path, so it carries nothing the client supplied.
func routePattern(ctx context.Context) string {
	if rctx := chi.RouteContext(ctx); rctx != nil {
		return rctx.RoutePattern()
	}
	return ""
}

// safeAuthMiddleware wraps middleware to handle nil auth components gracefully.
func (h *Handler) safeAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.authMiddleware == nil {
			// No authentication configured, proceed without auth.
			next.ServeHTTP(w, r)
			return
		}
		// Use the actual middleware.
		h.authMiddleware.OptionalAuth(next).ServeHTTP(w, r)
	})
}

// safeRequireAuth wraps middleware to handle nil auth components gracefully.
func (h *Handler) safeRequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.authMiddleware == nil {
			// No authentication configured - show error.
			http.Error(w, "Authentication required but not configured. Please set up OAuth provider environment variables.", http.StatusUnauthorized)
			return
		}
		// Use the actual middleware.
		h.authMiddleware.RequireAuth(next).ServeHTTP(w, r)
	})
}

// requireAdminSession refuses a request that is not an admin's.
//
// The admin routes sit under the safeRequireAdmin middleware, but the
// handler checks again: the middleware is one wiring change away from
// being dropped, and a handler that mutates per-user data must not
// depend on that. A missing session is a hard 401 and a non-admin is a
// 403 -- the guard runs before the form body is parsed, so a crafted
// request never reaches the parser on behalf of somebody who may not
// write.
func (h *Handler) requireAdminSession(w http.ResponseWriter, r *http.Request) (*sqlc.GetSessionByTokenRow, bool) {
	user, ok := auth.GetUserFromContext(r.Context())
	if !ok || user == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return nil, false
	}
	if !auth.IsAdminSession(user) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return nil, false
	}
	return user, true
}

// safeRequireAdmin wraps middleware to handle nil auth components gracefully.
func (h *Handler) safeRequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.authMiddleware == nil {
			// No authentication configured - show error.
			http.Error(w, "Admin access required but authentication not configured. Please set up OAuth provider environment variables.", http.StatusUnauthorized)
			return
		}
		// Use the actual middleware.
		h.authMiddleware.RequireAdmin(next).ServeHTTP(w, r)
	})
}
