package api

import (
	"net/http"
	"strings"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/web"
)

// csrfGuard refuses a mutating API request that authenticated with the
// session cookie but carries no CSRF token.
//
// The REST API is registered on the parent router, above the web
// router's own CSRF middleware, so a cookie-authenticated POST to
// /api/v1/... used to reach the handler with nothing but the session
// cookie. The session cookie is SameSite=Lax, so a foreign site
// cannot POST with it — but any same-site origin can (a sibling
// subdomain of the app's own domain), and that is enough to make a
// logged-in user's browser write to the API.
//
// The bearer path is exempt: an Authorization header cannot be set by
// a foreign origin, so a request that carries one is a script, not a
// browser. The web routes keep their own middleware (and their own
// error page): the guard covers the API paths only.
func csrfGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !csrfGuardApplies(r) {
			next.ServeHTTP(w, r)
			return
		}
		if !web.CSRFTokenMatches(r) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"CSRF token missing."}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// csrfGuardApplies reports whether the request is a cookie
// authenticated write that needs a CSRF token.
func csrfGuardApplies(r *http.Request) bool {
	if !web.CSRFEnabled() || !web.IsMutatingMethod(r.Method) {
		return false
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		return false
	}
	return auth.AuthMethod(r.Context()) == auth.AuthMethodSession
}
