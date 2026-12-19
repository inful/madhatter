package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHandleTeam_FiltersTheMemberList checks the name filter. With a
// dozen members the rota list was a wall of forms, and finding one
// person meant scrolling the page.
func TestHandleTeam_FiltersTheMemberList(t *testing.T) {
	ctx := context.Background()
	db, err := database.New(":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	_, err = db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	// No filter: everybody is listed.
	req := withUser(httptest.NewRequestWithContext(ctx, http.MethodGet, "/team", nil),
		"admin@example.com", "Admin", true)
	w := httptest.NewRecorder()
	h.handleTeam(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "Alice")
	assert.Contains(t, body, "Bob")
	assert.Contains(t, body, "Carol")

	// A filter: only the match is listed.
	req = withUser(httptest.NewRequestWithContext(ctx, http.MethodGet, "/team?name=ali", nil),
		"admin@example.com", "Admin", true)
	w = httptest.NewRecorder()
	h.handleTeam(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	body = w.Body.String()
	assert.Contains(t, body, "Alice",
		"the member who matches the filter must be listed")
	assert.NotContains(t, body, "Bob",
		"a member who does not match the filter must not be listed")
	assert.NotContains(t, body, "Carol",
		"a member who does not match the filter must not be listed")

	// A filter that matches nobody says so, instead of claiming the
	// team is empty.
	req = withUser(httptest.NewRequestWithContext(ctx, http.MethodGet, "/team?name=nobody", nil),
		"admin@example.com", "Admin", true)
	w = httptest.NewRecorder()
	h.handleTeam(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "No team member matches",
		"a filter that matches nobody must say so")
}

// TestHandleTeam_CollapsesThePerMemberForms checks the list reads as
// a list: the per-member forms sit behind a disclosure, so a dozen
// members are a dozen rows rather than a dozen forms.
func TestHandleTeam_CollapsesThePerMemberForms(t *testing.T) {
	ctx := context.Background()
	db, err := database.New(":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	_, err = db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	req := withUser(httptest.NewRequestWithContext(ctx, http.MethodGet, "/team", nil),
		"admin@example.com", "Admin", true)
	w := httptest.NewRecorder()
	h.handleTeam(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `<details class="member-details">`,
		"the per-member forms must sit behind a disclosure")
	assert.Contains(t, body, "WFH settings",
		"the disclosure must say what it opens")
	assert.Contains(t, body, `class="recurring-wfh-fieldset"`,
		"the recurring-WFH checkboxes must still be in the page")
}
