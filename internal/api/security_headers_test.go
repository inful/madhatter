package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPISurface_SendsTheSecurityHeaders pins that the API surface
// answers with the same defensive headers as the web pages.
//
// The headers were installed on the web router only, so
// /api/v1/holidays answered a browser with no Content-Security-Policy,
// no nosniff and no X-Frame-Options while /login sent all three.
func TestAPISurface_SendsTheSecurityHeaders(t *testing.T) {
	t.Setenv("CSRF_ENABLED", "false")
	t.Setenv("SESSION_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")

	db, err := database.New(filepath.Join(t.TempDir(), "headers.db"))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	server, err := NewServer(db, false)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/holidays", nil)
	w := httptest.NewRecorder()
	server.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)

	headers := w.Header()
	assert.Contains(t, headers.Get("Content-Security-Policy"), "default-src 'self'",
		"the API surface must send the CSP")
	assert.Equal(t, "nosniff", headers.Get("X-Content-Type-Options"))
	assert.Equal(t, "DENY", headers.Get("X-Frame-Options"))
	assert.Equal(t, "same-origin", headers.Get("Referrer-Policy"))
}

// TestAPISurface_TheOpenAPIPageIsNotServedInProduction pins that the
// browsable documentation page does not run a third-party script on
// the app's own origin.
//
// huma's documentation page loads the Stoplight bundle from
// unpkg.com. The OpenAPI spec itself is still served.
func TestAPISurface_TheOpenAPIPageIsNotServedInProduction(t *testing.T) {
	t.Setenv("CSRF_ENABLED", "false")
	t.Setenv("SESSION_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")

	db, err := database.New(filepath.Join(t.TempDir(), "docs.db"))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	server, err := NewServer(db, false)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/docs", nil)
	w := httptest.NewRecorder()
	server.router.ServeHTTP(w, req)

	assert.NotEqual(t, http.StatusOK, w.Code,
		"the production server must not serve the page that loads a CDN bundle")
	assert.NotContains(t, w.Body.String(), "unpkg.com",
		"no page on the app's origin may pull a script from a CDN")

	// The spec is still there: it is the part an API consumer needs.
	specReq := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/openapi.json", nil)
	specW := httptest.NewRecorder()
	server.router.ServeHTTP(specW, specReq)
	assert.Equal(t, http.StatusOK, specW.Code, "the OpenAPI spec is always served")
}

// TestAPISurface_TheOpenAPIPageIsServedInDevelopment pins that the
// documentation page is still there in development mode, with the CDN
// host in the CSP so the page works.
func TestAPISurface_TheOpenAPIPageIsServedInDevelopment(t *testing.T) {
	t.Setenv("CSRF_ENABLED", "false")

	db, err := database.New(filepath.Join(t.TempDir(), "devdocs.db"))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	server, err := NewServer(db, true)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/docs", nil)
	w := httptest.NewRecorder()
	server.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "unpkg.com")
	assert.Contains(t, w.Header().Get("Content-Security-Policy"), "https://unpkg.com",
		"the page loads a script from the CDN, so the CDN has to be in the policy")
}
