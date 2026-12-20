package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGantt_ZoomIsSharedBetweenThePages checks that the zoom level
// the reader chose on one page is the level the other page starts at.
// The requests page and the approval queue show the same chart; a
// reader who zooms to "month" on one should not arrive at the other
// on "week".
func TestGantt_ZoomIsSharedBetweenThePages(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID := addGuidanceMember(t, db, "Alice")
	createTestProposal(t, db, aliceID, "2027-03-01", "2027-03-02")

	// Act — the reader zooms to "month" on the requests page.
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests?zoom=month", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveRequests(rr, req)

	// Assert — the page shows the month view and remembers it.
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	// The zoom links carry the window the page is showing, the same
	// way they carry the status filter: a click must not throw away
	// what the reader chose.
	assert.Contains(t, rr.Body.String(),
		fmt.Sprintf(`href="/leave/requests?from=%s&amp;zoom=month" aria-current="page"`, requestsWindowStart(req)),
		"the requests page must show the level the reader asked for")

	zoomCookie := findCookie(rr, ganttZoomCookieName)
	require.NotNil(t, zoomCookie, "the chosen level must be remembered")
	assert.Equal(t, "month", zoomCookie.Value)

	// Act — the queue page, with no zoom in the URL, starts at the
	// remembered level.
	queueReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin/leave/queue", nil)
	queueReq = withUser(queueReq, "admin@example.com", "Admin", true)
	queueReq.AddCookie(zoomCookie)
	queueRR := httptest.NewRecorder()
	h.handleLeaveProposalQueue(queueRR, queueReq)

	// Assert — the queue shows the same level.
	require.Equal(t, http.StatusOK, queueRR.Code, "body=%s", queueRR.Body.String())
	assert.Contains(t, queueRR.Body.String(), `href="/admin/leave/queue?zoom=month" aria-current="page"`,
		"the queue must start at the level the reader chose on the other page")
}

// TestGantt_ZoomParameterWinsOverTheCookie checks that a zoom in the
// URL beats the remembered level: the link the reader clicked is the
// level they asked for.
func TestGantt_ZoomParameterWinsOverTheCookie(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID := addGuidanceMember(t, db, "Alice")
	createTestProposal(t, db, aliceID, "2027-03-01", "2027-03-02")

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests?zoom=day", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	req.AddCookie(&http.Cookie{Name: ganttZoomCookieName, Value: "month", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	rr := httptest.NewRecorder()
	h.handleLeaveRequests(rr, req)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	assert.Contains(t, rr.Body.String(),
		fmt.Sprintf(`href="/leave/requests?from=%s&amp;zoom=day" aria-current="page"`, requestsWindowStart(req)),
		"the level in the URL wins over the remembered one")

	zoomCookie := findCookie(rr, ganttZoomCookieName)
	require.NotNil(t, zoomCookie)
	assert.Equal(t, "day", zoomCookie.Value, "the remembered level follows the URL")
}
