package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLeavePages_CrossLinkEachOther checks that the two views of the
// leave domain — the requests page and the approval queue — can reach
// each other. Until now every page linked back to the dashboard and
// nowhere else, so a reader who landed on one could not see the same
// answers from another.
//
// The planning board used to be the third view. It is gone (the
// requests page's Gantt answers the same question over the whole
// horizon, and its month zoom is the board's view), so the two
// remaining views are the ones that have to reach each other.
func TestLeavePages_CrossLinkEachOther(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	memberID := addGuidanceMember(t, db, "Alice")
	createTestProposal(t, db, memberID, "2027-03-01", "2027-03-02")

	render := func(handler http.HandlerFunc, path string, admin bool) string {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
		req = withUser(req, "admin@example.com", "Admin", admin)
		// The template layer reads the request being rendered from
		// the writer the middleware carries it on. The test calls the
		// handler directly, so it stands in for the middleware here.
		rr := httptest.NewRecorder()
		handler(&requestWriter{ResponseWriter: rr, r: req}, req)
		require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
		return rr.Body.String()
	}

	requests := render(h.handleLeaveRequests, "/leave/requests", true)
	queue := render(h.handleLeaveProposalQueue, "/admin/leave/queue", true)

	// Each page links to the other, and marks itself.
	assert.Contains(t, requests, `href="/admin/leave/queue"`,
		"the requests page must reach the approval queue")
	assert.Contains(t, requests, `class="button is-small is-light" href="/leave/requests" aria-current="page"`,
		"the requests page must mark itself")

	assert.Contains(t, queue, `href="/leave/requests"`,
		"the queue must reach the requests page")
	assert.Contains(t, queue, `class="button is-small is-light" href="/admin/leave/queue" aria-current="page"`,
		"the queue must mark itself")

	// The board is gone: no page offers it any more.
	assert.NotContains(t, requests, `href="/leave/planning"`,
		"no page may link the retired planning board")
	assert.NotContains(t, queue, `href="/leave/planning"`,
		"no page may link the retired planning board")

	// The queue is admin-only, so a member is not offered it.
	member := render(h.handleLeaveRequests, "/leave/requests", false)
	assert.NotContains(t, member, `href="/admin/leave/queue"`,
		"a member must not be offered the approval queue")
	assert.Contains(t, queue, `href="/admin/leave/queue"`,
		"an admin is offered the approval queue")
}

// TestLeavePlanning_RedirectsToTheRequestsPage checks that the
// retired board sends its readers to the one home instead of a 404.
// A bookmarked board link is a link someone followed.
func TestLeavePlanning_RedirectsToTheRequestsPage(t *testing.T) {
	_, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/leave/planning", nil)
	rr := httptest.NewRecorder()
	h.handleLeavePlanningRedirect(rr, req)

	require.Equal(t, http.StatusMovedPermanently, rr.Code, "body=%s", rr.Body.String())
	assert.Equal(t, "/leave/requests", rr.Header().Get("Location"),
		"the board must redirect to the requests page")
}

// TestLeavePlanning_RedirectCarriesTheMonthView checks that a link
// into a month of the board lands on the month view of the chart
// rather than on the default week.
func TestLeavePlanning_RedirectCarriesTheMonthView(t *testing.T) {
	_, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/leave/planning?month=2027-03", nil)
	rr := httptest.NewRecorder()
	h.handleLeavePlanningRedirect(rr, req)

	require.Equal(t, http.StatusMovedPermanently, rr.Code, "body=%s", rr.Body.String())
	assert.Equal(t, "/leave/requests?zoom=month", rr.Header().Get("Location"),
		"a month link must land on the month view of the chart")
}
