package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/errreport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMissingAuthMiddleware_ResponseIsDiagnosable pins that a route
// which lost its auth middleware says so.
//
// mustGetUser panics — the tripwire stays — and the panic is recovered
// by the error-reporting middleware. Before the fix the recovery
// answered a bare "Internal server error.", which told the operator
// nothing: a mis-wired route looked like any other 500.
func TestMissingAuthMiddleware_ResponseIsDiagnosable(t *testing.T) {
	router := chi.NewRouter()
	// A route wired without the auth middleware: it reaches a handler
	// that expects a user in the context.
	router.Get("/miswired", func(w http.ResponseWriter, r *http.Request) {
		mustGetUser(r.Context())
	})

	handler := errreport.Middleware(router)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/miswired", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, "missing its authentication middleware",
		"the response must name the mis-wiring; body: %s", body)
	assert.Contains(t, body, "/miswired",
		"the response must name the route; body: %s", body)
	assert.NotContains(t, body, "Internal server error.",
		"a bare 500 is not diagnosable")
}
