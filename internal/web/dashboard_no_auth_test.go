package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/inful/madhatter/internal/database"
)

// TestDashboard_WithoutAuthenticationDoesNotPublishTheRoster pins the
// no-auth deployment contract.
//
// A deployment with no OAuth provider configured still starts — that is
// a deliberate, tested contract — but the rota, the team names and the
// birthdays must not reach an anonymous visitor. Before the fix the
// dashboard was registered in the public group when no auth middleware
// was wired, so GET / rendered the whole roster to anybody who asked.
//
// The sibling case (a provider configured but broken) refuses to start
// for exactly this reason.
func TestDashboard_WithoutAuthenticationDoesNotPublishTheRoster(t *testing.T) {
	db, err := database.New(t.TempDir() + "/noauth.db")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctx := context.Background()
	_, err = db.AddTeamMember(ctx, "Alice Example", "alice@example.com", nil)
	require.NoError(t, err)

	// No auth manager, no auth middleware: the shape of a deployment
	// that has not set up OAuth yet.
	h, err := NewHandlerConfig(HandlerConfig{DB: db})
	require.NoError(t, err)
	require.Nil(t, h.authMiddleware, "the fixture must have no auth middleware")

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, req)

	require.Equal(t, http.StatusServiceUnavailable, rec.Code,
		"the dashboard must not be served without authentication; body: %s", rec.Body.String())

	body := rec.Body.String()
	assert.NotContains(t, body, "Alice Example", "the roster must not be published")
	assert.NotContains(t, body, "alice@example.com", "the roster must not be published")
}
