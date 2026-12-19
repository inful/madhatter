package web

import (
	"html/template"
	"net/http"
	"strings"
	"sync/atomic"
)

// currentRequest holds a pointer to the in-flight http.Request while
// a handler is rendering. The template helpers read from it: the
// csrfToken helper needs the CSRF cookie, the navigation helper needs
// the path of the page being rendered.
//
// Why an atomic.Pointer rather than passing the request through the
// data map or as a context value:
//
//   - data map: would require touching every render site (and there
//     are 18 form templates, many of which build the data map
//     inline).
//   - context: template funcs don't have access to the request
//     context.
//
// The atomic pointer is safe because Go's net/http serves each
// request on a single goroutine, and the middleware sets the pointer
// immediately before the next handler runs (which executes the
// template). The same goroutine reads the pointer that the same
// goroutine wrote, so the relaxed atomic semantics of
// atomic.Pointer are sufficient.
//
// Two requests in flight at the same time can still overwrite each
// other: the pointer is global, so a helper may read the other
// request's path, count or CSRF cookie. The effect is cosmetic for
// the path and the count, and a CSRF mismatch (a rejected form
// submit) for the token — it never weakens the check, which compares
// the form value against the submitting browser's own cookie.
var currentRequest atomic.Pointer[http.Request]

// setCurrentRequest stores r for the duration of the current
// request. Called by csrfMiddleware. The matching
// clearCurrentRequest is called via defer.
func setCurrentRequest(r *http.Request) {
	currentRequest.Store(r)
}

// clearCurrentRequest is the defer partner to setCurrentRequest.
// Idempotent.
func clearCurrentRequest() {
	currentRequest.Store(nil)
}

// currentPath returns the path of the request being rendered, or the
// empty string when no request is in flight — a template rendered
// outside a request (a test, a background task).
func currentPath() string {
	r := currentRequest.Load()
	if r == nil {
		return ""
	}
	return r.URL.Path
}

// navCurrent returns the aria-current attribute for a navigation
// link when it points at the page being rendered, and the empty
// string otherwise.
//
// The menu marks the link for the current page with
// aria-current="page", so a reader can see where they are. The
// attribute is the marker; the style for it lives with the menu.
func navCurrent(path string) template.HTMLAttr {
	if !isCurrentPage(path) {
		return ""
	}
	return template.HTMLAttr(` aria-current="page"`)
}

// isCurrentPage reports whether a navigation link points at the page
// being rendered.
func isCurrentPage(path string) bool {
	current := currentPath()
	if current == "" {
		return false
	}
	// A trailing slash is the same page.
	return strings.TrimSuffix(current, "/") == strings.TrimSuffix(path, "/")
}
