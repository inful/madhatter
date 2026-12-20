package web

import "net/http"

// The API server protects its cookie-authenticated writes with the
// same double-submit token the web forms use. These helpers are the
// exported door to the package's CSRF logic: the token comparison
// itself stays in csrf.go, so the web middleware and the API guard
// cannot disagree about what a valid token is.

// CSRFEnabled reports whether the CSRF protection is on.
//
// The CSRF_ENABLED env var switches it off for the e2e harness and
// for tests that issue direct HTTP POSTs without a cookie jar.
func CSRFEnabled() bool {
	return csrfEnabled()
}

// IsMutatingMethod reports whether the HTTP method can change server
// state: POST, PUT, PATCH or DELETE.
func IsMutatingMethod(method string) bool {
	return isMutatingMethod(method)
}

// CSRFTokenMatches reports whether the request carries a valid
// double-submit CSRF token: the token in the request must match the
// csrf cookie.
//
// The token is read from the csrf_token field (the form body, or the
// query string for a JSON request) and from the X-CSRF-Token header.
// A header is safe here: a foreign origin cannot set one without a
// CORS preflight the app never answers.
func CSRFTokenMatches(r *http.Request) bool {
	if r == nil {
		return false
	}

	token := r.FormValue(csrfFormField)
	if token == "" {
		token = r.Header.Get("X-CSRF-Token")
	}
	if token == "" {
		return false
	}

	cookie, err := r.Cookie(csrfCookieName)
	if err != nil || cookie == nil || cookie.Value == "" {
		return false
	}
	return csrfTokensMatch(cookie.Value, token)
}
