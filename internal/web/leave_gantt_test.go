package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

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
	gantt, err := h.buildLeaveGantt(ctx, requests, "request-", ganttZoomWeek)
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
	column := ganttColumnOf(t, ganttAxis{Columns: gantt.Columns}, "2027-03-01")
	require.Equal(t, 4, column.OnSite)
	require.Equal(t, 3, column.Pending)
	require.True(t, column.BelowFloor, "the week drops under the floor if the requests are approved")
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

// TestParseGanttZoom checks that every level parses and that anything
// else falls back to the default instead of failing the page.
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

// TestGanttZoomLabels checks a level's unit, its button label and its
// base column width.
func TestGanttZoomLabels(t *testing.T) {
	require.Equal(t, "day", ganttZoomDay.unit())
	require.Equal(t, "Quarter", ganttZoomQuarter.label())
	require.InDelta(t, 3.1, ganttZoomWeek.baseWidthRem(), 0.0001)
}

// TestGanttZoomLinks checks the zoom buttons: the current level is the
// only active one, and the page's other parameters survive.
func TestGanttZoomLinks(t *testing.T) {
	keep := url.Values{"status": {"proposed"}, "zoom": {"week"}}
	links := ganttZoomLinks("/leave/requests", ganttZoomMonth, keep)

	require.Len(t, links, len(ganttZoomLevels))
	require.Equal(t, ganttZoomDay, links[0].Level)
	require.Equal(t, "Day", links[0].Label)
	require.True(t, links[2].Active, "the current level is marked")
	for i, link := range links {
		require.Equal(t, i == 2, link.Active, "only the current level is marked: %s", link.Level)
	}

	day := links[0].Href
	require.Contains(t, day, "zoom=day")
	require.Contains(t, day, "status=proposed", "the other parameters survive")
	require.NotContains(t, day, "zoom=week", "the stale zoom is replaced")
	require.True(t, strings.HasPrefix(day, "/leave/requests?"))
}

// TestGanttBuildAxis_DayLevel checks one column per day, and that the
// first of a month carries the month it opens.
func TestGanttBuildAxis_DayLevel(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	axis := ganttBuildAxis(ganttZoomDay, from, from.AddDate(0, 12, 0))

	require.Equal(t, from, axis.Start)
	require.Len(t, axis.Columns, 366, "one column per day over the horizon")
	require.Equal(t, 1, axis.Columns[0].Days)
	require.Equal(t, "15", axis.Columns[0].Short)
	require.True(t, axis.Columns[0].Today)

	// The first of a month carries the month it opens.
	firstOfJanuary := ganttColumnOf(t, axis, "2027-01-01")
	require.True(t, firstOfJanuary.NewPeriod)
	require.Equal(t, "Jan", firstOfJanuary.Period)
	require.False(t, ganttColumnOf(t, axis, "2027-01-02").NewPeriod)
}

// TestGanttBuildAxis_WeekLevel checks the first week is clipped to
// today yet keeps its Monday's identity.
func TestGanttBuildAxis_WeekLevel(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC) // A Tuesday.
	axis := ganttBuildAxis(ganttZoomWeek, from, from.AddDate(0, 12, 0))

	require.Equal(t, from, axis.Start, "the axis starts at today")
	require.Equal(t, 6, axis.Columns[0].Days, "the first week is clipped to today")
	require.Equal(t, "14 Dec", axis.Columns[0].Short, "the column keeps the week's identity")
	require.Equal(t, "Week of Monday 14 December 2026", axis.Columns[0].Title)
	require.Equal(t, "December", axis.Columns[0].Period)
	require.Equal(t, 7, axis.Columns[1].Days)
	require.Equal(t, "21 Dec", axis.Columns[1].Short)
	require.False(t, axis.Columns[1].NewPeriod)
}

// TestGanttBuildAxis_MonthLevel checks the month columns, including the
// one that opens a new year.
func TestGanttBuildAxis_MonthLevel(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	axis := ganttBuildAxis(ganttZoomMonth, from, from.AddDate(0, 12, 0))

	require.Equal(t, 17, axis.Columns[0].Days, "December is clipped to today")
	require.Equal(t, "Dec", axis.Columns[0].Short)
	require.Equal(t, 31, axis.Columns[1].Days, "January is whole")
	require.True(t, axis.Columns[1].NewPeriod, "January opens a new year")
	require.Equal(t, "2027", axis.Columns[1].Period)
}

// TestGanttBuildAxis_ColumnsAreProportional checks a column is as wide
// as the days it covers, and the columns fill the axis.
func TestGanttBuildAxis_ColumnsAreProportional(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	axis := ganttBuildAxis(ganttZoomMonth, from, from.AddDate(0, 12, 0))

	total := 0.0
	for _, column := range axis.Columns {
		total += column.Width
	}
	require.InDelta(t, 100.0, total, 0.01, "the columns fill the axis")

	february := ganttColumnOf(t, axis, "2027-02-15")
	march := ganttColumnOf(t, axis, "2027-03-15")
	require.Less(t, february.Width, march.Width, "a 28-day month is narrower than a 31-day one")
	require.InDelta(t, february.Left+february.Width, march.Left, 0.0001, "the columns touch")
}

// TestGanttBuildAxis_QuarterAndYearLevels checks the coarsest levels.
func TestGanttBuildAxis_QuarterAndYearLevels(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	quarter := ganttBuildAxis(ganttZoomQuarter, from, from.AddDate(0, 12, 0))
	require.Equal(t, "Q4", quarter.Columns[0].Short)
	require.Equal(t, "Quarter 4 of 2026", quarter.Columns[0].Title)
	require.Equal(t, "Q1", quarter.Columns[1].Short)
	require.Len(t, quarter.Columns, 5)

	year := ganttBuildAxis(ganttZoomYear, from, from.AddDate(0, 12, 0))
	require.Equal(t, "2026", year.Columns[0].Short)
	require.Equal(t, 17, year.Columns[0].Days, "2026 is clipped to today")
	require.Len(t, year.Columns, 2)
}

// TestGanttBuildAxis_MonthEndDoesNotOverflow checks that starting on
// the 31st does not skip a short month.
func TestGanttBuildAxis_MonthEndDoesNotOverflow(t *testing.T) {
	from := time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)
	axis := ganttBuildAxis(ganttZoomMonth, from, from.AddDate(0, 2, 0))

	require.Len(t, axis.Columns, 3)
	require.Equal(t, "Feb", axis.Columns[1].Short)
	require.Equal(t, 28, axis.Columns[1].Days)
	require.Equal(t, "Mar", axis.Columns[2].Short)
}

// TestGanttColumnTemplate checks equal columns collapse to a repeat and
// unequal ones get a percentage each.
func TestGanttColumnTemplate(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

	days := ganttBuildAxis(ganttZoomDay, from, from.AddDate(0, 12, 0))
	require.Contains(t, ganttColumnTemplate(days.Columns), "repeat(366,", "equal columns collapse")

	months := ganttBuildAxis(ganttZoomMonth, from, from.AddDate(0, 12, 0))
	template := ganttColumnTemplate(months.Columns)
	require.NotContains(t, template, "repeat(")
	require.Len(t, strings.Fields(template), 13, "one percentage per column")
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

// ganttColumnOf is the column a date falls in.
func ganttColumnOf(t *testing.T, axis ganttAxis, date string) ganttColumn {
	t.Helper()

	for i := range axis.Columns {
		column := &axis.Columns[i]
		if column.start.Format("2006-01-02") <= date && date <= column.end.Format("2006-01-02") {
			return *column
		}
	}
	t.Fatalf("no column for %s", date)
	return ganttColumn{}
}
