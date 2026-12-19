package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDashboard_NewTeamSaysWhatToDoNext checks the onboarding card.
// A team that has recorded nothing yet has nothing on the dashboard
// but an empty grid, so the card says what to do next — with links
// to the pages that do it.
func TestDashboard_NewTeamSaysWhatToDoNext(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	req := withUser(httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil),
		"alice@example.com", "Alice", true)
	rr := httptest.NewRecorder()
	h.handleDashboard(rr, req)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	assert.Contains(t, body, "Get started",
		"a new team must be told what to do next")
	assert.Contains(t, body, `href="/team"`,
		"the admin must be able to add the team members")
	assert.Contains(t, body, `href="/leave/report"`,
		"the first leave request must be one click away")
	assert.Contains(t, body, `href="/calendar"`,
		"the calendar subscription must be one click away")
}

// TestDashboard_NewTeamCardIsForAdminsAndMembers checks who sees
// which step: only an admin can add team members, so only an admin
// is offered that step.
func TestDashboard_NewTeamCardIsForAdminsAndMembers(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	req := withUser(httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil),
		"alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleDashboard(rr, req)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	assert.Contains(t, body, "Get started",
		"a new team must be told what to do next")
	assert.NotContains(t, body, `href="/team"`,
		"a member cannot add team members, so must not be offered it")
	assert.Contains(t, body, `href="/leave/report"`,
		"the first leave request must be one click away")
}

// TestDashboard_SettledTeamHasNoOnboardingCard checks the card goes
// away once the team has recorded something: a team that is being
// used does not need to be told how to start.
func TestDashboard_SettledTeamHasNoOnboardingCard(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	createTestProposal(t, db, memberID, "2027-03-01", "2027-03-02")

	req := withUser(httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil),
		"alice@example.com", "Alice", true)
	rr := httptest.NewRecorder()
	h.handleDashboard(rr, req)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	assert.NotContains(t, rr.Body.String(), "Get started",
		"a team that has already recorded a leave request has got going")
}
