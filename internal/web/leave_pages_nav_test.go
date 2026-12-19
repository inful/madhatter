package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLeavePages_CrossLinkEachOther checks that the three views of
// the leave domain — the board, the requests page and the approval
// queue — can reach each other. Until now every page linked back to
// the dashboard and nowhere else, so a reader who landed on one
// could not see the same answers from another.
func TestLeavePages_CrossLinkEachOther(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	memberID := addGuidanceMember(t, db, "Alice")
	createTestProposal(t, db, memberID, "2027-03-01", "2027-03-02")

	render := func(handler http.HandlerFunc, path string, admin bool) string {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
		req = withUser(req, "admin@example.com", "Admin", admin)
		// The template helpers read the request the middleware keeps
		// in flight to know which page is being rendered. The test
		// calls the handler directly, so it stands in for the
		// middleware here.
		setCurrentRequest(req)
		defer clearCurrentRequest()
		rr := httptest.NewRecorder()
		handler(rr, req)
		require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
		return rr.Body.String()
	}

	board := render(h.handleLeavePlanning, "/leave/planning", false)
	requests := render(h.handleLeaveRequests, "/leave/requests", false)
	queue := render(h.handleLeaveProposalQueue, "/admin/leave/queue", true)

	// Each page links to the other two, and marks itself.
	assert.Contains(t, board, `href="/leave/requests"`,
		"the board must reach the requests page")
	assert.Contains(t, board, `class="button is-small is-light" href="/leave/planning" aria-current="page"`,
		"the board must mark itself as the view you are on")

	assert.Contains(t, requests, `href="/leave/planning"`,
		"the requests page must reach the board")
	assert.Contains(t, requests, `class="button is-small is-light" href="/leave/requests" aria-current="page"`,
		"the requests page must mark itself")

	assert.Contains(t, queue, `href="/leave/planning"`,
		"the queue must reach the board")
	assert.Contains(t, queue, `class="button is-small is-light" href="/admin/leave/queue" aria-current="page"`,
		"the queue must mark itself")

	// The queue is admin-only, so a member is not offered it.
	assert.NotContains(t, board, `href="/admin/leave/queue"`,
		"a member must not be offered the approval queue")
	assert.Contains(t, queue, `href="/admin/leave/queue"`,
		"an admin is offered the approval queue")
}

// TestLeavePlanning_HasTheSiteNavigation checks that the board
// renders the user card. It is the one page that left it out, so it
// had no way to reach the rest of the app.
func TestLeavePlanning_HasTheSiteNavigation(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	memberID := addGuidanceMember(t, db, "Alice")
	createTestProposal(t, db, memberID, "2027-03-01", "2027-03-02")

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/planning", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeavePlanning(rr, req)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	assert.Contains(t, rr.Body.String(), `class="card global-user-menu"`,
		"the board must carry the site navigation")
}
