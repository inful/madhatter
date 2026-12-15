package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestLeaveGantt_ShowsRequestsAndCoverage checks the chart the admin
// decides on: every request is a bar on the member's lane, and the
// weeks the requests would thin out are flagged.
func TestLeaveGantt_ShowsRequestsAndCoverage(t *testing.T) {
	// Arrange — four members, three of them waiting for an answer in
	// the same week.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID := addGuidanceMember(t, db, "Alice")
	bobID := addGuidanceMember(t, db, "Bob")
	carolID := addGuidanceMember(t, db, "Carol")
	daveID := addGuidanceMember(t, db, "Dave")

	aliceRequest := createTestProposal(t, db, aliceID, "2027-03-01", "2027-03-02")
	createTestProposal(t, db, bobID, "2027-03-01", "2027-03-02")
	createTestProposal(t, db, carolID, "2027-03-01", "2027-03-02")

	requests, err := db.ListLeaveProposals(ctx)
	require.NoError(t, err)

	// Act
	gantt, err := h.buildLeaveGantt(ctx, requests, "request-")
	require.NoError(t, err)

	// Assert — the request is a bar on Alice's lane, and it points at
	// the request.
	alice := ganttLane(t, gantt, aliceID)
	require.Len(t, alice.Bars, 1)
	require.Equal(t, ganttStateProposed, alice.Bars[0].State)
	require.Equal(t, aliceRequest, alice.Bars[0].RequestID)
	require.Contains(t, alice.Bars[0].Title, "2027-03-01")

	// Dave asked for nothing, so his lane is empty.
	require.Empty(t, ganttLane(t, gantt, daveID).Bars)

	// The week the requests land in holds four people today and would
	// hold one if they were all approved — under the floor.
	week := ganttWeekOf(t, gantt, "2027-03-01")
	require.Equal(t, 4, week.OnSite)
	require.Equal(t, 3, week.Pending)
	require.True(t, week.BelowFloor, "the week drops under the floor if the requests are approved")
}

// TestLeaveGantt_RendersOnTheRequestsPage checks the chart is on the
// page the admin opens.
func TestLeaveGantt_RendersOnTheRequestsPage(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID := addGuidanceMember(t, db, "Alice")
	createTestProposal(t, db, aliceID, "2027-03-01", "2027-03-02")

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveRequests(rr, req)

	// Assert
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	require.Contains(t, body, "leave-gantt", "the chart is on the page")
	require.Contains(t, body, "leave-gantt-proposed", "the request is drawn as a bar")
}

func TestParseGanttZoom(t *testing.T) {
	cases := map[string]ganttZoom{
		"day": ganttZoomDay, "week": ganttZoomWeek, "month": ganttZoomMonth,
		"quarter": ganttZoomQuarter, "year": ganttZoomYear,
		"": ganttZoomWeek, "fortnight": ganttZoomWeek, "DAY": ganttZoomWeek,
	}
	for value, want := range cases {
		require.Equal(t, want, parseGanttZoom(value), "zoom=%q", value)
	}
}

func TestGanttZoomLabels(t *testing.T) {
	require.Equal(t, "day", ganttZoomDay.unit())
	require.Equal(t, "Quarter", ganttZoomQuarter.label())
	require.InDelta(t, 3.1, ganttZoomWeek.baseWidthRem(), 0.0001)
}

func TestGanttZoomLinks(t *testing.T) {
	keep := url.Values{"status": {"proposed"}, "zoom": {"week"}}
	links := ganttZoomLinks("/leave/requests", ganttZoomMonth, keep)

	require.Len(t, links, len(ganttZoomLevels))
	require.Equal(t, ganttZoomDay, links[0].Level)
	require.Equal(t, "Day", links[0].Label)
	require.True(t, links[2].Active, "the current level is marked")
	require.False(t, links[0].Active)

	day := links[0].Href
	require.Contains(t, day, "zoom=day")
	require.Contains(t, day, "status=proposed", "the other parameters survive")
	require.NotContains(t, day, "zoom=week", "the stale zoom is replaced")
	require.True(t, strings.HasPrefix(day, "/leave/requests?"))
}

// ganttLane is the lane of one member.
func ganttLane(t *testing.T, gantt *leaveGantt, memberID string) ganttRow {
	t.Helper()

	for _, row := range gantt.Rows {
		if row.MemberID == memberID {
			return row
		}
	}
	t.Fatalf("no lane for member %s", memberID)
	return ganttRow{}
}

// ganttWeekOf is the week a date falls in.
func ganttWeekOf(t *testing.T, gantt *leaveGantt, date string) ganttWeek {
	t.Helper()

	for i := range gantt.Weeks {
		week := &gantt.Weeks[i]
		if week.Label <= date && date <= week.end.Format("2006-01-02") {
			return *week
		}
	}
	t.Fatalf("no week for %s", date)
	return ganttWeek{}
}
