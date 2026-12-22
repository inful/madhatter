package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIError_BodyCarriesNoDatabaseDetail pins that a server-side
// failure does not put the database error in the response body.
//
// huma turns each variadic error of `huma.Error4xx/5xx(msg, err)`
// into an ErrorDetail whose Message is err.Error(), and writes the
// details into the `errors` array of the problem+json body. A raw
// SQLite error therefore told every authenticated caller the schema —
// "UNIQUE constraint failed: team_members.email (2067)" — which is
// the fingerprint surface the web layer already closed (see
// web.httpError). The cause belongs in the log and the error tracker;
// the body carries the message alone.
func TestAPIError_BodyCarriesNoDatabaseDetail(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	// The member already exists, so the INSERT trips the UNIQUE
	// constraint on team_members.email.
	_, err := server.db.AddTeamMember(context.Background(), "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	sessionToken := sessionTokenFor(t, server, "error-admin@example.com", true)
	sessionCookie := &http.Cookie{Name: "session_token", Value: sessionToken, Path: "/", HttpOnly: true, Secure: false, SameSite: http.SameSiteLaxMode} //nolint:gosec // G124 false positive: cookie attributes are explicit (test fixture, not a real credential).

	body := map[string]any{"name": "Alice Again", "email": "alice@example.com"}
	w := doJSONRequest(t, server, http.MethodPost, "/api/v1/team", body, nil,
		[]*http.Cookie{sessionCookie})

	require.Equal(t, http.StatusBadRequest, w.Code,
		"a duplicate email is the caller's mistake, not a server fault; body: %s", w.Body.String())

	respBody := w.Body.String()
	assert.NotContains(t, respBody, "UNIQUE constraint failed",
		"the database error must not reach the client; body: %s", respBody)
	assert.NotContains(t, respBody, "team_members",
		"the table name must not reach the client; body: %s", respBody)
	assert.NotContains(t, respBody, "constraint",
		"the constraint name must not reach the client; body: %s", respBody)
	assert.Contains(t, respBody, "already exists",
		"the public message must stay; body: %s", respBody)
}

// TestAPIError_HelpersCarryNoDetail pins the helpers themselves: the
// error the client sees carries the message and nothing else, and the
// cause goes to the log and the error tracker.
func TestAPIError_HelpersCarryNoDetail(t *testing.T) {
	cause := errors.New("UNIQUE constraint failed: team_members.email (2067)")

	server := internalError(context.Background(), "Failed to add team member", cause)
	assert.Equal(t, http.StatusInternalServerError, server.GetStatus())
	assert.NotContains(t, server.Error(), "UNIQUE constraint failed",
		"the body carries no detail")
	assert.Contains(t, server.Error(), "Failed to add team member",
		"the public message stays")

	caller := badRequest(context.Background(), "Invalid team member.", cause)
	assert.Equal(t, http.StatusBadRequest, caller.GetStatus())
	assert.NotContains(t, caller.Error(), "UNIQUE constraint failed",
		"the body carries no detail")
	assert.Contains(t, caller.Error(), "Invalid team member.",
		"the public message stays")
}

// TestAPIError_PlainErrorCarriesNoDetail pins the helper the plain
// (non-HUMA) handlers use.
//
// The calendar feed routes are plain chi handlers — they are public
// and live outside the HUMA surface — so they need a responder of
// their own: the cause goes to the log and the error tracker, the
// body carries the message alone. The helper had no test at all, so
// a later edit could have put the raw error back without anything
// noticing.
func TestAPIError_PlainErrorCarriesNoDetail(t *testing.T) {
	cause := errors.New("UNIQUE constraint failed: team_members.email (2067)")

	rec := httptest.NewRecorder()
	plainError(context.Background(), rec, http.StatusInternalServerError, "Failed to generate the calendar feed.", cause)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	body := rec.Body.String()
	assert.NotContains(t, body, "UNIQUE constraint failed",
		"the body carries no detail")
	assert.NotContains(t, body, "team_members",
		"the table name must not reach the client")
	assert.Contains(t, body, "Failed to generate the calendar feed.",
		"the public message stays")
}
