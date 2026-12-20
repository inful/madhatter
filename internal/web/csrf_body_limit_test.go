package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCSRF_AnOversizedFormIsNotRead pins the body limit.
//
// The CSRF middleware reads the body to find the token, so the limit
// belongs there: a handler's own MaxBytesReader comes after the body
// has been read and never fires. A form larger than the limit must be
// refused — the token at the end of it is never reached, and the
// handler never sees the request.
func TestCSRF_AnOversizedFormIsNotRead(t *testing.T) {
	t.Setenv("CSRF_ENABLED", "true")

	reached := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})
	h := csrfMiddleware(next)

	// A body larger than the form limit, with the CSRF token at the
	// very end — the part a reader without a limit would reach.
	body := "filler=" + strings.Repeat("x", 2<<20) + "&csrf_token=the-token"
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/submit", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "the-token"}) //nolint:gosec // G124 false positive: test fixture cookie.

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusForbidden, rec.Code,
		"an oversized form must be refused, body=%s", rec.Body.String())
	assert.False(t, reached,
		"the handler must not see a request whose body was truncated")
}

// TestCSRF_AFormWithinTheLimitIsRead pins the other half: a form
// inside the limit must reach the handler with its token.
func TestCSRF_AFormWithinTheLimitIsRead(t *testing.T) {
	t.Setenv("CSRF_ENABLED", "true")

	reached := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})
	h := csrfMiddleware(next)

	body := "name=Alice&csrf_token=the-token"
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/submit", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "the-token"}) //nolint:gosec // G124 false positive: test fixture cookie.

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	assert.True(t, reached, "the handler must see a request within the limit")
}
