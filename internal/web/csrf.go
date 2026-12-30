package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/inful/madhatter/internal/auth"
)

// csrfCookieName is the name of the double-submit CSRF
// cookie. The token is also the value the form field
// must echo. We don't use the `__Host-` prefix because that
// prefix requires Secure=true, which is incompatible with
// the dev-mode HTTP setup; production deployments terminate
// TLS at a proxy and get Secure=true via the existing
// isHTTPSRequest detection in security_headers.go.
const csrfCookieName = "csrf"

// csrfFormField is the hidden form-field name every
// state-changing form must include. The handler reads the
// POST body, compares the form value to the cookie value
// in constant time, and rejects mismatches with 403.
const csrfFormField = "csrf_token"

// csrfExemptPaths are the paths the CSRF check does not cover.
//
// /unsubscribe is the RFC 8058 one-click unsubscribe endpoint.
//
// Every email carries `List-Unsubscribe-Post:
// List-Unsubscribe=One-Click`, and a mail client that honors it
// POSTs to the URL instead of opening a browser. That POST carries no
// CSRF cookie and no form field, so the check refused it with 403 —
// the client ignored the 403, the member believed they had
// unsubscribed, and the mail kept coming.
//
// The HMAC token in the query string is the only auth on this path and
// there is no session to forge, so the check is skipped for it. The
// sibling POST /unsubscribe/resume is a state change (it re-enables the
// notifications) and keeps its protection.
//
// The GET on /unsubscribe renders the confirmation page and changes
// nothing — only the POST writes — so the exemption covers a POST
// that a mail client makes on its own.
//
// /errreport is the endpoint the browser posts its failures to.
//
// The browser reports a failure with sendBeacon, which cannot carry a
// form field, and a failure on the login page happens before there is
// a session to forge. The endpoint changes nothing: it forwards a
// message to the error tracker and answers 202. Nothing about it is a
// state change an attacker could ride.
var csrfExemptPaths = map[string]bool{
	"/unsubscribe": true,
	"/errreport":   true,
}

// requestWriter carries the request being served alongside the
// response writer. The template layer needs the request to render the
// values that belong to it — the CSRF token, the current path, the
// pending leave count — and the writer is what carries them there:
// the handler passes the same writer down to the renderer.
//
// It replaced a global pointer to the in-flight request (issue
// #117). That pointer was overwritten by any other request in flight
// at the same time, so a form could carry another request's CSRF
// token and be refused on submit, and the navigation could mark the
// wrong page as current.
type requestWriter struct {
	http.ResponseWriter
	r *http.Request
	// pendingLeaveCount is the size of the approval queue, set by
	// the middleware that counts it. It lives here rather than in
	// the request's context because the writer is what the template
	// layer can see.
	pendingLeaveCount int
}

// csrfTokenKey is the context key under which the CSRF middleware
// puts the token it minted for the request it is serving.
type csrfTokenKey struct{}

// csrfTokenFor returns the CSRF token the page being rendered must
// carry.
//
// The middleware mints a token and writes it to the RESPONSE cookie.
// The page has to carry the same value, so the middleware also puts it
// in the request context: on the request that mints the cookie the
// browser has not got it yet, and a page that read the cookie alone
// rendered an empty token — so the first POST from the first page was
// refused with 403. A request that already carries the cookie keeps
// its own token.
func csrfTokenFor(r *http.Request) string {
	if r == nil {
		return ""
	}
	if token, ok := r.Context().Value(csrfTokenKey{}).(string); ok && token != "" {
		return token
	}
	c, err := r.Cookie(csrfCookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

// csrfToken is the template helper exposed under the name
// `csrfToken`. It returns the CSRF cookie value of the request the
// page is being rendered for, or the empty string if there is none
// (e.g., a request that bypassed the middleware, or a test rendering
// a template directly). The empty value is the safe default: a form
// rendered with an empty csrf_token will not pass the POST-side CSRF
// check, which is the desired behavior for a request that didn't
// establish a token.
//
// The value comes from the page's data map, which the template layer
// fills with the request being rendered. It used to be read from a
// global pointer to the in-flight request, which any other request
// in flight overwrote — so a form could carry another request's token
// and be refused on submit (issue #117).
func csrfToken(data map[string]any) string {
	token, _ := data["CSRFToken"].(string)
	return token
}

// csrfTokenBytes is the entropy of the per-session CSRF
// token. 32 bytes (256 bits) is well above any practical
// brute-force threshold and matches the project's other
// random-token lengths (session token, OAuth state).
const csrfTokenBytes = 32

// csrfCookieMaxAge is the lifetime of the CSRF cookie in
// seconds. 12 hours covers a workday session; a user who
// lets the browser sit overnight gets a fresh token on
// their next request.
const csrfCookieMaxAge = 12 * 60 * 60

// csrfEnabled reads the CSRF_ENABLED env var at middleware
// construction time. The default is true so production
// deployments get CSRF protection out of the box — the
// security review (#3) is explicit that a strict CSRF
// posture for all mutating routes is the desired
// behavior. Set CSRF_ENABLED=false to opt out (dev
// environments, the e2e harness, integration tests that
// issue direct HTTP POSTs without the cookie).
func csrfEnabled() bool {
	raw := os.Getenv("CSRF_ENABLED")
	if raw == "" {
		return true
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return true
	}
	return v
}

// csrfMiddleware returns a middleware that enforces the
// double-submit CSRF pattern on every request it wraps.
//
// On every response, if the request doesn't already carry a
// csrf cookie, the middleware sets one with a fresh
// 32-byte random token. On every mutating request (POST /
// PUT / PATCH / DELETE) the middleware reads the csrf_token
// form field and compares it to the cookie value in
// constant time; mismatches are rejected with 403.
//
// GET / HEAD / OPTIONS bypass the check. Safe methods
// can't mutate server state, so the protection is
// unnecessary; bypassing them keeps the dev login HTML
// render and every existing GET route working without
// template changes.
//
// Two POST paths are exempt too: /unsubscribe, the RFC 8058
// one-click endpoint a mail client POSTs to, and /errreport, the
// endpoint the browser posts its failures to. See
// csrfExemptPaths for why each one carries its own auth.
//
// CSRF_ENABLED defaults to true so production deployments
// get protection out of the box. Set CSRF_ENABLED=false
// to opt out — used by the e2e harness (which POSTs
// directly via httptest) and by dev-mode flows that
// don't go through a browser cookie jar.
//
// The middleware also carries the request on the response writer, so
// the template layer can read it while rendering: the csrfToken
// helper needs the CSRF cookie, the navigation helper needs the path
// of the page being rendered. The writer travels with the response,
// so a handler cannot read a stale request after returning.
func csrfMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !csrfEnabled() {
			w = &requestWriter{ResponseWriter: w, r: r}
			next.ServeHTTP(w, r)
			return
		}

		// A static asset needs no token. The cookie is set on every
		// response, so every stylesheet and script the browser fetched
		// set one — the reader carried a CSRF cookie they never used,
		// and the header went out on every asset request.
		if strings.HasPrefix(r.URL.Path, staticPathPrefix) {
			w = &requestWriter{ResponseWriter: w, r: r}
			next.ServeHTTP(w, r)
			return
		}

		// Set the cookie on every response if the request
		// doesn't already have one. The token is also the
		// session identifier for the CSRF check, so once
		// it's been minted we don't rotate it on every
		// response — that would force legitimate POSTs
		// to chase a moving target.
		cookie, _ := r.Cookie(csrfCookieName)
		token := ""
		if cookie == nil {
			minted, err := newCSRFToken()
			if err != nil {
				httpError(w, r, http.StatusInternalServerError, "Failed to mint CSRF token.", err)
				return
			}
			token = minted
			setCSRFCookie(w, r, token)
		} else {
			token = cookie.Value
			// Refresh the cookie's expiry so a long-lived
			// session doesn't see the token expire out
			// from under it. The value is preserved.
			setCSRFCookie(w, r, token)
		}

		// Put the token in the request context, so the page this
		// response renders carries the same value the cookie will
		// hold: on a request that mints the cookie the browser has
		// not got it yet, and a page that read the cookie alone
		// rendered an empty token — so the first POST from the
		// first page was refused.
		r = r.WithContext(context.WithValue(r.Context(), csrfTokenKey{}, token))
		w = &requestWriter{ResponseWriter: w, r: r}

		if !isMutatingMethod(r.Method) || csrfExemptPaths[r.URL.Path] {
			next.ServeHTTP(w, r)
			return
		}

		// The restore's body is read by its own handler, after the
		// admin check. Reading it here would parse up to 50 MB for a
		// request that is not even authenticated yet: the router's
		// middleware runs before the route group's, so an anonymous
		// POST could make the server hold 32 MB in memory and the rest
		// in a temp file before it was refused. The handler checks the
		// token itself.
		if r.URL.Path == databaseRestorePath {
			next.ServeHTTP(w, r)
			return
		}

		// Read the token from the form body. r.FormValue
		// parses application/x-www-form-urlencoded and
		// multipart/form-data; JSON bodies are out of
		// scope (the API layer is a different surface).
		//
		// The size limit belongs here: this is where the body is
		// read, so a handler's own MaxBytesReader comes too late —
		// the body has already been consumed. Forms are small.
		r.Body = http.MaxBytesReader(w, r.Body, requestBodyLimit(r))
		if !csrfTokenValid(r) {
			httpError(w, r, http.StatusForbidden, "CSRF token missing or mismatched.", nil)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// maxFormBytes is the largest form body the app accepts. Every form
// in the app is small; the one upload (the database restore) has its
// own, larger limit.
const maxFormBytes = 1 << 20

// csrfTokenValid reports whether the request carries the CSRF token
// that matches its cookie.
//
// The middleware checks this for every mutating request it reads the
// body of. The restore's body is read by its own handler, after the
// admin check, so the handler checks the token itself.
func csrfTokenValid(r *http.Request) bool {
	formToken := strings.TrimSpace(r.FormValue(csrfFormField))
	cookieToken, _ := r.Cookie(csrfCookieName)
	if formToken == "" || cookieToken == nil || cookieToken.Value == "" {
		return false
	}
	return csrfTokensMatch(cookieToken.Value, formToken)
}

// requestBodyLimit returns the largest body the request may carry.
//
// A form is small. The one upload — the database restore — has its own,
// larger limit, and its body is read by its own handler after the
// admin check, not here.
func requestBodyLimit(_ *http.Request) int64 {
	return maxFormBytes
}

// isMutatingMethod reports whether the HTTP method can
// change server state. POST, PUT, PATCH, and DELETE are
// the standard set; OPTIONS is excluded because it's
// preflight-style and never has a body.
func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

// newCSRFToken returns a fresh 32-byte random token,
// base64url-encoded. The encoding makes the token safe to
// drop into a cookie value or a form field without escaping.
func newCSRFToken() (string, error) {
	b := make([]byte, csrfTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// setCSRFCookie writes the CSRF token cookie to the
// response. Path is "/" so every form on the site sees the
// token; HttpOnly is set so client-side JavaScript can't
// read the value (the form field, not the cookie, is what
// the client sends); Secure is set when the request reached
// the server over TLS or via the X-Forwarded-Proto
// forwarding proxy convention.
func setCSRFCookie(w http.ResponseWriter, r *http.Request, token string) {
	secure := r.TLS != nil || isForwardedHTTPS(r)
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124 false positive: cookie has Secure / HttpOnly / SameSite=Strict
		Name:     csrfCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   csrfCookieMaxAge,
	})
}

// isForwardedHTTPS reports whether a trusted reverse proxy
// is telling us the original request was HTTPS. The rule lives in
// internal/auth (IsSecureRequest) so that every cookie decision in
// the app — the session cookie, the OAuth state cookie, and this CSRF
// cookie — agrees on what "over HTTPS" means.
func isForwardedHTTPS(r *http.Request) bool {
	return auth.IsSecureRequest(r)
}

// csrfTokensMatch reports whether two CSRF tokens compare
// equal. Uses subtle.ConstantTimeCompare so an attacker
// can't recover the cookie value byte-by-byte from
// response timing. Length mismatches are rejected first;
// subtle.ConstantTimeCompare returns 0 for different-length
// inputs (a length-based timing leak of its own) and we
// close that channel by short-circuiting on length.
func csrfTokensMatch(cookie, form string) bool {
	if len(cookie) != len(form) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(cookie), []byte(form)) == 1
}
