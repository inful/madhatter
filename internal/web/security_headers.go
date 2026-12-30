package web

import (
	"net/http"

	"github.com/inful/madhatter/internal/auth"
)

// securityHeadersMiddleware adds the defensive HTTP response headers
// the project's deployment checklist calls for. Apply globally
// below the recovery / logging middleware and above the request
// router.
//
// The headers here are deliberately strict because the app is
// server-rendered HTML with no third-party scripts and no embedded
// iframes; loosen them only with a documented threat model.
func securityHeadersMiddleware(next http.Handler) http.Handler {
	return SecurityHeadersMiddleware("")(next)
}

// SecurityHeadersMiddleware returns the middleware that adds the
// defensive HTTP response headers to every response.
//
// The API surface uses it too: the headers were installed on the web
// router only, so /api/v1/holidays answered a browser with no
// Content-Security-Policy, no nosniff and no X-Frame-Options while
// /login sent all three.
//
// allowedScriptHost names a host whose scripts and styles the page may
// load — the empty string allows none, which is the rule everywhere
// except the development-only OpenAPI page.
func SecurityHeadersMiddleware(allowedScriptHost string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()

			// Don't let browsers MIME-sniff a body away from its declared
			// Content-Type. Cheap defense against content-type confusion
			// attacks on user-uploaded content (backup .db downloads etc.).
			h.Set("X-Content-Type-Options", "nosniff")

			// Strict no-iframe. Clickjacking defense for an app that has
			// no legitimate use of being framed.
			h.Set("X-Frame-Options", "DENY")

			// Only send the Referer header to same-origin requests. Stops
			// leaking URL paths (which can include invite tokens in some
			// flows) to third parties via outbound links.
			h.Set("Referrer-Policy", "same-origin")

			// Limit what the browser is allowed to load and where it can
			// send data. 'self' covers our own origin for scripts, styles,
			// images, and connections. data: is whitelisted for img-src
			// only (the avatar / favicon code paths embed tiny data URIs).
			// 'unsafe-inline' is permitted on style-src because the Go html
			// templates include inline style attributes; tightening this
			// requires per-template nonces and is out of scope here.
			//
			// All third-party assets (HTMX, Bulma, FontAwesome + webfonts)
			// are vendored under /static/ and served by the staticHandler
			// mounted on the chi router, so the CSP no longer needs any
			// CDN host allows. Dropping them keeps the browser from
			// silently blocking new external dependencies if the base
			// template gains one in the future.
			scriptSrc := "'self'"
			styleSrc := "'self' 'unsafe-inline'"
			if allowedScriptHost != "" {
				// The one exception: huma's OpenAPI page loads the
				// Stoplight bundle from a CDN. The page runs on the app's
				// own origin, so the host has to be in the policy — which
				// is why that page is served in development mode only.
				scriptSrc += " https://" + allowedScriptHost
				styleSrc += " https://" + allowedScriptHost
			}
			h.Set("Content-Security-Policy",
				"default-src 'self'; "+
					"img-src 'self' data:; "+
					"style-src "+styleSrc+"; "+
					"script-src "+scriptSrc+"; "+
					// canvas-confetti (the dashboard's full-team +
					// birthday confetti bursts) spawns a Web Worker
					// for particle physics. Without an explicit
					// worker-src, Chromium falls back to script-src,
					// which the strict 'self' directive blocks and
					// the worker never starts — the confetti appears
					// to do nothing. issue #62.
					"worker-src 'self' blob:; "+
					"font-src 'self'; "+
					"connect-src 'self'; "+
					"frame-ancestors 'none'; "+
					"form-action 'self'; "+
					"base-uri 'self'")

			// HSTS only when the request reached us over HTTPS (direct or
			// via a trusted proxy). The decision is the app's one rule
			// (auth.IsSecureRequest), the same one the session cookie,
			// the OAuth state cookie and the CSRF cookie use: the header
			// and the cookie flags cannot disagree about what "over
			// HTTPS" means. Sending HSTS over HTTP leaks the directive to
			// network observers and can lock users out of misconfigured
			// origins.
			if auth.IsSecureRequest(r) {
				h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
			}

			next.ServeHTTP(w, r)
		})
	}
}
