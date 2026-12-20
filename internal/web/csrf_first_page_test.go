package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCSRF_TheFirstPageCarriesTheToken pins the token on the page
// that mints it.
//
// The middleware mints a token and writes it to the RESPONSE cookie,
// but the page read the token back from the REQUEST — which has no
// cookie yet. So the first page a browser sees carries an empty
// csrf_token, and the first POST from that page is refused with 403.
// The unsubscribe link is the case that matters: a member clicking it
// from their mail client has no cookie yet, so "Resume notifications"
// never worked.
func TestCSRF_TheFirstPageCarriesTheToken(t *testing.T) {
	t.Setenv("CSRF_ENABLED", "true")

	var rendered string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// What the template layer does: read the token for the page.
		rendered = csrfTokenFor(r)
		w.WriteHeader(http.StatusOK)
	})
	h := csrfMiddleware(next)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotEmpty(t, rendered, "the first page must carry the token it mints")

	// The cookie must carry the same value, or the POST would be
	// refused for a different reason.
	cookie := findCookie(rec, csrfCookieName)
	require.NotNil(t, cookie, "the middleware must set the cookie")
	assert.Equal(t, cookie.Value, rendered,
		"the page and the cookie must carry the same token")
}

// TestCSRF_APageWithACookieCarriesThatToken pins that a request that
// already has the cookie keeps its own token — the middleware must not
// mint a second one.
func TestCSRF_APageWithACookieCarriesThatToken(t *testing.T) {
	t.Setenv("CSRF_ENABLED", "true")

	var rendered string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rendered = csrfTokenFor(r)
		w.WriteHeader(http.StatusOK)
	})
	h := csrfMiddleware(next)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "the-existing-token"}) //nolint:gosec // G124 false positive: test fixture cookie.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "the-existing-token", rendered,
		"the page must carry the token the browser already has")
}

// TestCSRF_TheFirstPageCanPost pins the end of the story: a form
// rendered by the first page can be submitted, because the token it
// carries is the one the cookie now holds.
func TestCSRF_TheFirstPageCanPost(t *testing.T) {
	t.Setenv("CSRF_ENABLED", "true")

	// The "page" reads the token and renders it into a form.
	var formToken string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		formToken = csrfTokenFor(r)
		w.WriteHeader(http.StatusOK)
	})
	h := csrfMiddleware(next)

	getReq := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)

	cookie := findCookie(getRec, csrfCookieName)
	require.NotNil(t, cookie)
	require.NotEmpty(t, formToken)

	// The browser now has the cookie and posts the form the page
	// rendered.
	postReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/submit",
		strings.NewReader(csrfFormField+"="+formToken))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.AddCookie(cookie)
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postReq)

	assert.Equal(t, http.StatusOK, postRec.Code,
		"the first POST from the first page must be accepted, body=%s", postRec.Body.String())
}
