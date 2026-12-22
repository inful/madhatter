package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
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
	require.True(t, column.BelowFloor, "the column drops under the floor if the requests are approved")
}

// TestLeaveGantt_FloorIgnoresPermanentlyRemoteMembers pins the floor
// the planning board paints against: the on-site pool — the active
// members minus the ones who never come on site — like the seat-cap
// picker and the dashboard count it.
func TestLeaveGantt_FloorIgnoresPermanentlyRemoteMembers(t *testing.T) {
	// Arrange — ten active members, two of them permanently remote.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	for _, name := range []string{"Alice", "Bob", "Carol", "Dave", "Erin", "Frank", "Grace", "Heidi"} {
		addGuidanceMember(t, db, name)
	}
	remoteOne := addGuidanceMember(t, db, "Remote One")
	require.NoError(t, db.SetTeamMemberPermanentWFH(ctx, remoteOne))
	remoteTwo := addGuidanceMember(t, db, "Remote Two")
	require.NoError(t, db.SetTeamMemberPermanentWFH(ctx, remoteTwo))

	// Act
	gantt, err := h.buildLeaveGantt(ctx, nil, "request-", ganttZoomWeek)
	require.NoError(t, err)

	// Assert — the pool's floor (8 eligible members), not the
	// headcount's.
	require.Equal(t, 4, gantt.Floor,
		"the gantt floor must be computed on the on-site pool, not the whole headcount")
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

// TestLeaveGantt_NamesTheColumnNumbers checks that the two numbers
// in a column's head say what they are. The column is narrow, so
// the names live in the tooltip and in text only a screen reader
// sees — but a reader must never have to guess which number is the
// headcount and which is the queue.
func TestLeaveGantt_NamesTheColumnNumbers(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID := addGuidanceMember(t, db, "Alice")
	createTestProposal(t, db, aliceID, "2027-03-01", "2027-03-02")

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin/leave/queue", nil)
	req = withUser(req, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalQueue(rr, req)

	// Assert
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	require.Contains(t, body, `class="leave-gantt-column-count" title="`,
		"the headcount carries a tooltip naming it")
	require.Contains(t, body, "on site</span>",
		"the headcount says what it is for a screen reader")
	require.Contains(t, body, "waiting for a decision</span>",
		"the queue says what it is for a screen reader")
	require.Contains(t, body, "header carries two numbers",
		"the help must name both numbers")
}

// TestLeaveGantt_RendersTheZoomControl checks the chart draws the
// zoom buttons, the columns and the grid template they share with the
// lanes' gridlines.
func TestLeaveGantt_RendersTheZoomControl(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID := addGuidanceMember(t, db, "Alice")
	first := createTestProposal(t, db, aliceID, "2027-03-01", "2027-03-02")
	second := createTestProposal(t, db, aliceID, "2027-04-05", "2027-04-06")

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin/leave/queue?zoom=month", nil)
	req = withUser(req, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalQueue(rr, req)

	// Assert
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	require.Contains(t, body, "leave-gantt-zoom")
	require.Contains(t, body, "zoom=day")
	require.Contains(t, body, "zoom=quarter")
	require.Contains(t, body, "leave-gantt-column", "the columns are drawn")
	require.Contains(t, body, "--gantt-columns:", "the columns carry their grid template")
	require.Contains(t, body, "smallest on-site headcount over the days it covers", "the help names the span")

	// Each card's approve and deny forms carry the level on their own, so
	// dropping either input fails here.
	zoomInput := `name="zoom" value="month"`
	for _, id := range []string{first, second} {
		for _, action := range []string{"approve", "deny"} {
			form := regexp.MustCompile(`(?s)<form[^>]*action="/leave/proposals/` + id + `/` + action + `".*?</form>`).FindString(body)
			require.NotEmpty(t, form, "the %s form of %s is drawn", action, id)
			require.Contains(t, form, zoomInput, "the %s form of %s carries the level", action, id)
		}
	}
	require.Equal(t, 4, strings.Count(body, `name="zoom"`), "two cards, two forms each, and no other zoom input")
}

// ganttRendered renders a page with the chart at a level and returns
// the body, plus the chart the page was built from: the first period
// and column anchors depend on today, so the tests read them from it.
func ganttRendered(t *testing.T, target string, zoom ganttZoom, serve func(*Handler, http.ResponseWriter, *http.Request), admin bool) (string, *leaveGantt) {
	t.Helper()

	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()
	aliceID := addGuidanceMember(t, db, "Alice")
	createTestProposal(t, db, aliceID, "2027-03-01", "2027-03-02")

	gantt, err := h.buildLeaveGantt(ctx, nil, "request-", zoom)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	req = withUser(req, "admin@example.com", "Admin", admin)
	rr := httptest.NewRecorder()
	serve(h, rr, req)
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())

	body := rr.Body.String()
	seen := map[string]bool{}
	for _, match := range regexp.MustCompile(`id="(gantt-[^"]+)"`).FindAllStringSubmatch(body, -1) {
		require.False(t, seen[match[1]], "the id %s is on the page twice", match[1])
		seen[match[1]] = true
	}
	return body, gantt
}

// TestLeaveGantt_RendersThePeriodRow checks the day view: the period
// row links up to the week, and the day row is plain text.
func TestLeaveGantt_RendersThePeriodRow(t *testing.T) {
	// Act
	body, gantt := ganttRendered(t, "/admin/leave/queue?zoom=day", ganttZoomDay,
		(*Handler).handleLeaveProposalQueue, true)

	// Assert — the period row links up, the day row is plain text.
	anchor := gantt.Periods[0].Anchor
	require.True(t, strings.HasPrefix(anchor, "gantt-week-"), "anchor=%s", anchor)
	require.Contains(t, body, "leave-gantt-periods")
	require.Contains(t, body, `id="`+anchor+`"`)
	require.Contains(t, body, "zoom=week#"+anchor, "the period links up, to that period")
	require.Contains(t, body, fmt.Sprintf(`style="grid-column: 1 / span %d"`, gantt.Periods[0].Span), "the period spans its columns")
	require.NotContains(t, body, "--gantt-periods")
	require.Contains(t, body, `id="`+gantt.Columns[0].Anchor+`"`)
	require.Contains(t, body, `aria-label="`+gantt.Periods[0].Label+` — week view"`)
	require.NotContains(t, body, `class="leave-gantt-column-label" href`, "the day row is not a link")
}

// TestLeaveGantt_RendersThePeriodRowAtTheWeekLevel checks the week
// view: the month above links up, the week below links down to its days.
func TestLeaveGantt_RendersThePeriodRowAtTheWeekLevel(t *testing.T) {
	// Act
	body, gantt := ganttRendered(t, "/admin/leave/queue?zoom=week", ganttZoomWeek,
		(*Handler).handleLeaveProposalQueue, true)

	// Assert
	period, column := gantt.Periods[0].Anchor, gantt.Columns[0].Anchor
	require.True(t, strings.HasPrefix(period, "gantt-month-"), "anchor=%s", period)
	require.True(t, strings.HasPrefix(column, "gantt-week-"), "anchor=%s", column)
	require.Contains(t, body, `id="`+period+`"`)
	require.Contains(t, body, `id="`+column+`"`)
	require.Contains(t, body, "zoom=month#"+period, "the month links up")
	// A column links down to the finer view's column that holds its first day.
	first := gantt.Columns[0].start.Format("2006-01-02")
	require.Contains(t, body, `class="leave-gantt-column-label" href="/admin/leave/queue?zoom=day#gantt-day-`+first+`"`,
		"the week links down to its days")
	require.Contains(t, body, `aria-label="`+gantt.Periods[0].Label+` — month view"`)
	require.Contains(t, body, `aria-label="`+gantt.Columns[0].Short+` — day view"`)
}

// TestLeaveGantt_RendersThePeriodRowAtTheQuarterLevel checks the
// quarter view: the year above is plain text, the quarter below links
// down to its months, and the page's filter survives while a flash
// payload does not.
func TestLeaveGantt_RendersThePeriodRowAtTheQuarterLevel(t *testing.T) {
	// Act
	body, gantt := ganttRendered(t, "/leave/requests?zoom=quarter&status=proposed&leave_proposal_approved=ok",
		ganttZoomQuarter, (*Handler).handleLeaveRequests, false)

	// Assert
	period, column := gantt.Periods[0].Anchor, gantt.Columns[0].Anchor
	require.True(t, strings.HasPrefix(period, "gantt-year-"), "anchor=%s", period)
	require.True(t, strings.HasPrefix(column, "gantt-quarter-"), "anchor=%s", column)
	require.Contains(t, body, `id="`+period+`"`)
	require.NotContains(t, body, "#"+period, "the year row is not a link")
	month := "gantt-month-" + gantt.Columns[0].start.Format("2006-01") + "-01"
	require.Contains(t, body, "status=proposed&amp;zoom=month#"+month, "the quarter links down and keeps the filter")
	require.Contains(t, body, `aria-label="`+gantt.Columns[0].Short+` — month view"`)
	require.NotContains(t, body, `aria-label="`+gantt.Periods[0].Label+` —`, "the year is plain text")
	links := regexp.MustCompile(`href="[^"]*#gantt-[^"]*"`).FindAllString(body, -1)
	require.NotEmpty(t, links)
	for _, link := range links {
		require.NotContains(t, link, "leave_proposal_approved", "no link replays the flash")
	}
}

// TestLeaveGantt_UnknownZoomFallsBackToWeek checks a bad parameter
// still renders the page, at the default level.
func TestLeaveGantt_UnknownZoomFallsBackToWeek(t *testing.T) {
	// Arrange
	ctx := context.Background()
	_, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests?zoom=fortnight", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveRequests(rr, req)

	// Assert
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	require.Contains(t, rr.Body.String(), "A red week is one")
}

// TestLeaveGantt_YearZoomFallsBackToWeek checks an old bookmark to the
// removed year view still renders the page, at the week level.
func TestLeaveGantt_YearZoomFallsBackToWeek(t *testing.T) {
	// Arrange
	ctx := context.Background()
	_, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests?zoom=year", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveRequests(rr, req)

	// Assert
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	require.Contains(t, rr.Body.String(), "A red week is one")
}

func TestLeaveProposalApprove_KeepsTheZoom(t *testing.T) {
	// Arrange — an admin approves a request from the month view.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID := addGuidanceMember(t, db, "Alice")
	proposal := createTestProposal(t, db, aliceID, "2027-03-01", "2027-03-02")

	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/proposals/"+proposal+"/approve", strings.NewReader("zoom=month"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withChiParam(req, proposal)
	req = withUser(req, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalApprove(rr, req)

	// Assert — the redirect comes back to the same resolution.
	require.Equal(t, http.StatusSeeOther, rr.Code)
	location := rr.Header().Get("Location")
	u, err := url.Parse(location)
	require.NoError(t, err)
	require.Equal(t, "/admin/leave/queue", u.Path)
	require.Equal(t, "month", u.Query().Get("zoom"))
	require.Equal(t, "ok", u.Query().Get("leave_proposal_approved"))

	flash := PopFlash(httptest.NewRequestWithContext(ctx, http.MethodGet, location, nil))
	require.NotNil(t, flash, "the flash must survive the round-trip")
	require.Equal(t, FlashKindLeaveProposalApproved, flash.Kind)

	// The queue at that URL must not hand the flash on to its zoom links.
	page := httptest.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	page = withUser(page, "admin@example.com", "Admin", true)
	pageRR := httptest.NewRecorder()
	h.handleLeaveProposalQueue(pageRR, page)
	require.Equal(t, http.StatusOK, pageRR.Code, "body=%s", pageRR.Body.String())
	body := pageRR.Body.String()
	require.Contains(t, body, "zoom=quarter", "the zoom links are drawn")
	hrefs := regexp.MustCompile(`href="/admin/leave/queue\?[^"#]*zoom=[^"#]*"`).FindAllString(body, -1)
	require.Len(t, hrefs, len(ganttZoomLevels))
	for _, href := range hrefs {
		require.NotContains(t, href, "leave_proposal_approved", "no zoom link replays the flash")
	}
}

func TestLeaveProposalDeny_KeepsTheZoom(t *testing.T) {
	// Arrange — an admin declines a request from the month view.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID := addGuidanceMember(t, db, "Alice")
	proposal := createTestProposal(t, db, aliceID, "2027-03-01", "2027-03-02")

	form := url.Values{"zoom": {"month"}, "denial_reason": {"Cover needed"}}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/proposals/"+proposal+"/deny", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withChiParam(req, proposal)
	req = withUser(req, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalDeny(rr, req)

	// Assert — the redirect comes back to the same resolution.
	require.Equal(t, http.StatusSeeOther, rr.Code)
	location := rr.Header().Get("Location")
	u, err := url.Parse(location)
	require.NoError(t, err)
	require.Equal(t, "/admin/leave/queue", u.Path)
	require.Equal(t, "month", u.Query().Get("zoom"))
	require.Equal(t, "ok", u.Query().Get("leave_proposal_denied"))

	flash := PopFlash(httptest.NewRequestWithContext(ctx, http.MethodGet, location, nil))
	require.NotNil(t, flash, "the flash must survive the round-trip")
	require.Equal(t, FlashKindLeaveProposalDenied, flash.Kind)
}

// TestGanttZoomLevels checks the four levels the chart offers.
func TestGanttZoomLevels(t *testing.T) {
	require.Equal(t, []ganttZoom{ganttZoomDay, ganttZoomWeek, ganttZoomMonth, ganttZoomQuarter}, ganttZoomLevels)
	require.Equal(t, ganttZoomWeek, parseGanttZoom("year"), "the year view is gone")
	require.Equal(t, ganttZoomWeek, parseGanttZoom("fortnight"))
}

// TestParseGanttZoom checks that every level parses and that anything
// else falls back to the default instead of failing the page.
func TestParseGanttZoom(t *testing.T) {
	cases := map[string]ganttZoom{
		"day": ganttZoomDay, "week": ganttZoomWeek, "month": ganttZoomMonth,
		"quarter": ganttZoomQuarter,
		"":        ganttZoomWeek, "fortnight": ganttZoomWeek, "DAY": ganttZoomWeek,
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

// ganttAxisFor builds an axis at the given level, over a horizon that
// starts on the given day. The handler has no holiday feed, so the only
// days it skips are the weekends.
func ganttAxisFor(t *testing.T, zoom ganttZoom, from time.Time, months int) ganttAxis {
	t.Helper()

	h := &Handler{}
	return h.ganttBuildAxis(zoom, from, from.AddDate(0, months, 0))
}

// TestGanttBuildAxis_DayLevel checks one column per working day, and
// that the first working day of a month carries the month it opens.
func TestGanttBuildAxis_DayLevel(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	axis := ganttAxisFor(t, ganttZoomDay, from, 12)

	require.Equal(t, from, axis.Start)
	require.Len(t, axis.Columns, 262, "one column per working day over the horizon")
	require.Equal(t, 1, axis.Columns[0].Days)
	require.Equal(t, "15", axis.Columns[0].Short)
	require.True(t, axis.Columns[0].Today)

	// The first working day of a month carries the month it opens.
	firstOfJanuary := ganttColumnOf(t, axis, "2027-01-01")
	require.True(t, firstOfJanuary.NewPeriod)
	require.Equal(t, "Jan", firstOfJanuary.Period)
	require.False(t, ganttColumnOf(t, axis, "2027-01-04").NewPeriod)
}

// TestGanttBuildAxis_SkipsWeekendsAndHolidays checks the axis holds
// the days the team works and nothing else.
func TestGanttBuildAxis_SkipsWeekendsAndHolidays(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	h := &Handler{holidayLookup: guidanceHolidayLookup{holidays: map[string]string{
		"2026-12-25": "Christmas Day",
	}}}
	axis := h.ganttBuildAxis(ganttZoomDay, from, from.AddDate(0, 12, 0))

	for _, column := range axis.Columns {
		day := column.start
		require.NotEqual(t, time.Saturday, day.Weekday(), "%s is a Saturday", column.Label)
		require.NotEqual(t, time.Sunday, day.Weekday(), "%s is a Sunday", column.Label)
		require.NotEqual(t, "2026-12-25", column.Label, "Christmas Day is not a working day")
	}
	require.Len(t, axis.Columns, 261, "the holiday takes one working day off the axis")
}

// TestGanttBuildAxis_WeekLevel checks the first week holds the working
// days that are left and keeps its Monday's identity.
func TestGanttBuildAxis_WeekLevel(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC) // A Tuesday.
	axis := ganttAxisFor(t, ganttZoomWeek, from, 12)

	require.Equal(t, from, axis.Start, "the axis starts at today")
	require.Equal(t, 4, axis.Columns[0].Days, "Tuesday to Friday")
	require.Equal(t, "W51", axis.Columns[0].Short, "the column is the ISO week")
	require.Equal(t, "2026-12-14", axis.Columns[0].Label, "the column keeps the week's Monday")
	require.Equal(t, "Week of Monday 14 December 2026", axis.Columns[0].Title)
	require.Equal(t, "December", axis.Columns[0].Period)
	require.Equal(t, 5, axis.Columns[1].Days)
	require.Equal(t, "W52", axis.Columns[1].Short)
	require.False(t, axis.Columns[1].NewPeriod)
}

// TestGanttBuildAxis_WeekLevelFillsTheAxis checks the clipped first
// week does not leave the columns short of the axis.
func TestGanttBuildAxis_WeekLevelFillsTheAxis(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	axis := ganttAxisFor(t, ganttZoomWeek, from, 12)

	total, days := 0.0, 0
	for _, column := range axis.Columns {
		total += column.Width
		days += column.Days
	}
	require.Equal(t, 4, axis.Columns[0].Days)
	require.InDelta(t, 100.0, total, 0.01, "the columns fill the axis")
	require.Equal(t, axis.Days, days, "the columns cover every working day once")
}

// TestGanttBuildAxis_LastColumnIsClipped checks the final column ends
// at the horizon, so it is shorter than its period.
func TestGanttBuildAxis_LastColumnIsClipped(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	horizonEnd := from.AddDate(0, 12, 0) // A Wednesday, 2027-12-15.

	h := &Handler{}
	week := h.ganttBuildAxis(ganttZoomWeek, from, horizonEnd)
	lastWeek := week.Columns[len(week.Columns)-1]
	require.Equal(t, "2027-12-13", lastWeek.Label)
	require.Equal(t, 3, lastWeek.Days, "Monday to Wednesday")
	require.Equal(t, horizonEnd, lastWeek.end)

	quarter := h.ganttBuildAxis(ganttZoomQuarter, from, horizonEnd)
	lastQuarter := quarter.Columns[len(quarter.Columns)-1]
	require.Equal(t, "Q4", lastQuarter.Short)
	require.Equal(t, horizonEnd, lastQuarter.end)
	require.Less(t, lastQuarter.Days, 60, "the last quarter is clipped to the horizon")
}

// TestGanttBuildAxis_NewPeriodAcrossTheYear checks a column that opens
// January after December opens a new period at the fine levels.
func TestGanttBuildAxis_NewPeriodAcrossTheYear(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	horizonEnd := from.AddDate(0, 12, 0)

	h := &Handler{}
	week := h.ganttBuildAxis(ganttZoomWeek, from, horizonEnd)
	require.False(t, ganttColumnOf(t, week, "2026-12-29").NewPeriod, "still December")
	january := ganttColumnOf(t, week, "2027-01-04")
	require.Equal(t, "W01", january.Short)
	require.True(t, january.NewPeriod, "the first week to open January")
	require.Equal(t, "January", january.Period)

	day := h.ganttBuildAxis(ganttZoomDay, from, horizonEnd)
	require.False(t, ganttColumnOf(t, day, "2026-12-31").NewPeriod)
	require.True(t, ganttColumnOf(t, day, "2027-01-01").NewPeriod)
}

// TestGanttBuildAxis_MonthLevel checks the month columns, including the
// one that opens a new year.
func TestGanttBuildAxis_MonthLevel(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	axis := ganttAxisFor(t, ganttZoomMonth, from, 12)

	require.Equal(t, 13, axis.Columns[0].Days, "December is clipped to today")
	require.Equal(t, "Dec", axis.Columns[0].Short)
	require.Equal(t, 21, axis.Columns[1].Days, "January is whole")
	require.True(t, axis.Columns[1].NewPeriod, "January opens a new year")
	require.Equal(t, "2027", axis.Columns[1].Period)
}

// TestGanttBuildAxis_ColumnsAreProportional checks a column is as wide
// as the working days it covers, and the columns fill the axis.
func TestGanttBuildAxis_ColumnsAreProportional(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	axis := ganttAxisFor(t, ganttZoomMonth, from, 12)

	total := 0.0
	for _, column := range axis.Columns {
		total += column.Width
	}
	require.InDelta(t, 100.0, total, 0.01, "the columns fill the axis")

	february := ganttColumnOf(t, axis, "2027-02-15")
	march := ganttColumnOf(t, axis, "2027-03-15")
	require.Less(t, february.Width, march.Width, "a shorter month is narrower")
	require.InDelta(t, february.Left+february.Width, march.Left, 0.0001, "the columns touch")
}

// TestGanttBuildAxis_QuarterLevel checks the coarsest level.
func TestGanttBuildAxis_QuarterLevel(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	quarter := ganttAxisFor(t, ganttZoomQuarter, from, 12)
	require.Equal(t, "Q4", quarter.Columns[0].Short)
	require.Equal(t, "Quarter 4 of 2026", quarter.Columns[0].Title)
	require.Equal(t, "Q1", quarter.Columns[1].Short)
	require.Len(t, quarter.Columns, 5)
}

// TestGanttBuildAxis_MonthEndDoesNotOverflow checks that starting on
// the 31st does not skip a short month.
func TestGanttBuildAxis_MonthEndDoesNotOverflow(t *testing.T) {
	from := time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC) // A Sunday.
	axis := ganttAxisFor(t, ganttZoomMonth, from, 2)

	require.Len(t, axis.Columns, 2)
	require.Equal(t, "Feb", axis.Columns[0].Short, "the axis starts on the next working day")
	require.Equal(t, "Mar", axis.Columns[1].Short)
	require.Equal(t, 20, axis.Columns[0].Days, "February's working days")
}

// TestGanttColumnTemplate checks equal columns collapse to a repeat and
// unequal ones get a percentage each.
func TestGanttColumnTemplate(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

	days := ganttAxisFor(t, ganttZoomDay, from, 12)
	require.Contains(t, ganttColumnTemplate(days.Columns), "repeat(262,", "equal columns collapse")

	months := ganttAxisFor(t, ganttZoomMonth, from, 12)
	template := ganttColumnTemplate(months.Columns)
	require.NotContains(t, template, "repeat(")
	require.Len(t, strings.Fields(template), 13, "one percentage per column")

	// No columns is no template, not a panic.
	require.Empty(t, ganttColumnTemplate(nil))
}

// TestGanttBars_WFHBarIsTitledWFH pins the WFH bar's tooltip: it
// names the state the way the rest of the pages do — with the
// abbreviation. The chart is the only place that spells a state out
// in its own tooltip, and a long phrase there does not fit the bar.
func TestGanttBars_WFHBarIsTitledWFH(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	axis := ganttAxisFor(t, ganttZoomDay, from, 12)

	inputs := planningInputs{
		members: []database.TeamMember{{ID: "alice", Name: "Alice"}},
		wfh:     []database.WFHRequest{{MemberID: "alice", Date: "2026-12-16"}},
	}

	bars := ganttBars(inputs, nil, axis)

	require.Len(t, bars["alice"], 1, "Alice has one WFH bar")
	require.Equal(t, ganttStateWFH, bars["alice"][0].State)
	require.Equal(t, "WFH: 2026-12-16", bars["alice"][0].Title,
		"the tooltip names the state with the abbreviation the pages use")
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

// TestGanttBars_LandOnTheWorkingDays checks a bar is placed by the
// working days it covers: a leave from Friday to Monday covers two
// columns, and a leave that ends on a Saturday ends on Friday's.
func TestGanttBars_LandOnTheWorkingDays(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC) // A Tuesday.
	axis := ganttAxisFor(t, ganttZoomDay, from, 12)
	day := 100 / float64(axis.Days)

	// Friday 18 December to Monday 21 December: the weekend is not on
	// the chart, so the two working days sit on adjacent columns and
	// the bar covers both.
	friday := ganttLeft("2026-12-18", axis)
	monday := ganttLeft("2026-12-21", axis)
	require.InDelta(t, day, monday-friday, 0.0001, "the weekend leaves no gap between the columns")
	require.InDelta(t, 2*day, ganttWidth("2026-12-18", "2026-12-21", axis), 0.0001, "Friday and Monday are two working days")

	// A leave that ends on a Saturday ends on Friday's column.
	require.InDelta(t, day, ganttWidth("2026-12-18", "2026-12-19", axis), 0.0001, "the Saturday adds no width")

	// A leave that starts before the axis starts is drawn from its left
	// edge.
	require.InDelta(t, 0.0, ganttLeft("2026-12-14", axis), 0.0001, "the bar is clipped to the axis")
}

// TestLeaveRequests_ZoomLinksKeepOnlyTheStatus checks the zoom links
// carry the status filter and nothing else of the page's query.
func TestLeaveRequests_ZoomLinksKeepOnlyTheStatus(t *testing.T) {
	ctx := context.Background()
	_, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	hrefs := func(target string) []string {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		req = withUser(req, "alice@example.com", "Alice", false)
		rr := httptest.NewRecorder()
		h.handleLeaveRequests(rr, req)
		require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
		return regexp.MustCompile(`href="/leave/requests\?[^"#]*zoom=[^"#]*"`).FindAllString(rr.Body.String(), -1)
	}

	// The filter form carries the level, or the next filter snaps back to week.
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests?zoom=month", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveRequests(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	filterForm := regexp.MustCompile(`(?s)<form[^>]*action="/leave/requests".*?</form>`).FindString(rr.Body.String())
	require.NotEmpty(t, filterForm, "the status filter form is drawn")
	require.Contains(t, filterForm, `<input type="hidden" name="zoom" value="month">`)

	filtered := hrefs("/leave/requests?status=proposed&leave_proposal_approved=ok&zoom=month")
	require.Len(t, filtered, len(ganttZoomLevels))
	for _, href := range filtered {
		require.Contains(t, href, "status=proposed")
		require.NotContains(t, href, "leave_proposal_approved")
	}

	unfiltered := hrefs("/leave/requests?zoom=month")
	require.Len(t, unfiltered, len(ganttZoomLevels))
	for _, href := range unfiltered {
		require.NotContains(t, href, "status=")
	}
}

// TestGanttBuildAxis_TodayIsTheFirstColumn checks the first column is
// marked as today at every level, not only at the day level.
func TestGanttBuildAxis_TodayIsTheFirstColumn(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	axis := ganttAxisFor(t, ganttZoomWeek, from, 12)

	require.True(t, axis.Columns[0].Today, "the first column is where the reader stands")
	require.False(t, axis.Columns[1].Today)
}

// TestGanttBuildAxis_HolidayShortensTheWeek checks a week that holds a
// public holiday holds fewer working days than the weeks around it.
func TestGanttBuildAxis_HolidayShortensTheWeek(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	h := &Handler{holidayLookup: guidanceHolidayLookup{holidays: map[string]string{
		"2026-12-25": "Christmas Day",
	}}}
	axis := h.ganttBuildAxis(ganttZoomWeek, from, from.AddDate(0, 12, 0))

	require.Equal(t, 4, ganttColumnOf(t, axis, "2026-12-24").Days, "the week of Christmas Day")
	require.Equal(t, 5, ganttColumnOf(t, axis, "2027-03-10").Days, "an ordinary week")
}

// TestGanttBars_SkipTheHolidays checks a bar that spans a public
// holiday covers the working days around it, and not the holiday.
func TestGanttBars_SkipTheHolidays(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	h := &Handler{holidayLookup: guidanceHolidayLookup{holidays: map[string]string{
		"2026-12-25": "Christmas Day",
	}}}
	axis := h.ganttBuildAxis(ganttZoomDay, from, from.AddDate(0, 12, 0))
	day := 100 / float64(axis.Days)

	// Thursday 24 and Monday 28 December are working days; Christmas
	// Day and the weekend between them are not.
	require.InDelta(t, 2*day, ganttWidth("2026-12-24", "2026-12-28", axis), 0.0001)
}

// TestGanttCoverage_CountsTheWorkingDays checks a column's on-site
// count is the smallest over the days it shows: a leave recorded on a
// Saturday does not thin the week the chart draws.
func TestGanttCoverage_CountsTheWorkingDays(t *testing.T) {
	// Arrange — two members, one of them away on a Saturday.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID := addGuidanceMember(t, db, "Alice")
	addGuidanceMember(t, db, "Bob")
	_, err := db.CreateLeaveRecord(ctx, aliceID, "2026-12-19", "2026-12-19", database.LeaveTypeLeave)
	require.NoError(t, err)

	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	horizonEnd := from.AddDate(0, 12, 0)
	inputs, err := h.loadPlanningInputs(ctx, from, horizonEnd)
	require.NoError(t, err)

	// Act
	axis := h.ganttBuildAxis(ganttZoomWeek, from, horizonEnd)
	columns := ganttCoverageBand(inputs, axis, 1)

	// Assert — both members are on site every working day of that week.
	require.Equal(t, 2, columns[0].OnSite, "the Saturday leave does not thin the week")
}

func TestGanttPeriods_DayLevel(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	axis := ganttAxisFor(t, ganttZoomDay, from, 12)

	require.Equal(t, "W51", axis.Periods[0].Label, "the week above the first days")
	require.Equal(t, "gantt-week-2026-12-14", axis.Periods[0].Anchor)
	require.Equal(t, ganttZoomWeek, axis.Periods[0].Level, "row 1 goes up")
	require.Equal(t, "15", axis.Columns[0].Short)
	require.Empty(t, axis.Columns[0].Level, "nothing below the day view")
	require.Equal(t, "gantt-day-2026-12-15", axis.Columns[0].Anchor)
}

func TestGanttPeriods_WeekLevel(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	axis := ganttAxisFor(t, ganttZoomWeek, from, 12)

	require.Equal(t, "December", axis.Periods[0].Label)
	require.Equal(t, ganttZoomMonth, axis.Periods[0].Level)
	require.Equal(t, "W51", axis.Columns[0].Short, "row 2 is the ISO week")
	require.Equal(t, ganttZoomDay, axis.Columns[0].Level, "row 2 goes down")
	require.Equal(t, "gantt-week-2026-12-14", axis.Columns[0].Anchor)
}

func TestGanttPeriods_ISOWeekNumber(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	axis := ganttAxisFor(t, ganttZoomWeek, from, 12)

	require.Equal(t, "W53", ganttColumnOf(t, axis, "2026-12-28").Short)
	require.Equal(t, "W01", ganttColumnOf(t, axis, "2027-01-04").Short, "the ISO year rolls before the calendar year")
}

func TestGanttPeriods_TileTheAxis(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	axis := ganttAxisFor(t, ganttZoomDay, from, 12)

	columns := 0
	for _, period := range axis.Periods {
		columns += period.Span
	}
	require.Equal(t, len(axis.Columns), columns, "the periods cover every column")
	require.Equal(t, 1, axis.Periods[0].First, "a period starts where its first column does")
}

func TestGanttPeriods_AreContiguousAtEveryLevel(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

	for _, zoom := range ganttZoomLevels {
		t.Run(string(zoom), func(t *testing.T) {
			axis := ganttAxisFor(t, zoom, from, 12)

			require.Equal(t, 1, axis.Periods[0].First)
			for i := 1; i < len(axis.Periods); i++ {
				previous := axis.Periods[i-1]
				require.Positive(t, previous.Span, "period %d covers a column", i-1)
				require.Equal(t, previous.First+previous.Span, axis.Periods[i].First, "period %d starts where the one before ends", i)
			}
			last := axis.Periods[len(axis.Periods)-1]
			require.Equal(t, len(axis.Columns), last.First+last.Span-1, "the last period ends at the last column")
		})
	}
}

func TestGanttPeriods_AnchorsAreUniqueOnAPage(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

	for _, zoom := range ganttZoomLevels {
		t.Run(string(zoom), func(t *testing.T) {
			axis := ganttAxisFor(t, zoom, from, 12)

			seen := map[string]bool{}
			for _, period := range axis.Periods {
				require.False(t, seen[period.Anchor], "duplicate id %s", period.Anchor)
				seen[period.Anchor] = true
			}
			for _, column := range axis.Columns {
				require.False(t, seen[column.Anchor], "duplicate id %s", column.Anchor)
				seen[column.Anchor] = true
			}
		})
	}
}

func TestGanttPeriods_WeekAcrossTheMonthBoundary(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	axis := ganttAxisFor(t, ganttZoomWeek, from, 12)

	week := ganttColumnOf(t, axis, "2026-12-28")
	weekIndex := 0
	for i := range axis.Columns {
		if axis.Columns[i].Label == week.Label {
			weekIndex = i + 1
		}
	}
	require.Equal(t, "2026-12-28", week.Label)
	require.Equal(t, "2027-01-01", week.end.Format("2006-01-02"), "the week runs into January")

	december := axis.Periods[0]
	require.Equal(t, "December", december.Label)
	require.Equal(t, "gantt-month-2026-12-01", december.Anchor)
	require.Equal(t, weekIndex, december.First+december.Span-1, "December ends with the week of 28 December")

	january := axis.Periods[1]
	require.Equal(t, "January", january.Label)
	require.Equal(t, weekIndex+1, january.First, "January opens with the next week")
	require.Equal(t, "W01", ganttColumnOf(t, axis, "2027-01-04").Short)
}

func TestGanttPeriods_TopAndBottomOfTheLevels(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

	month := ganttAxisFor(t, ganttZoomMonth, from, 12)
	require.Equal(t, "Q4", month.Periods[0].Label)
	require.Equal(t, ganttZoomQuarter, month.Periods[0].Level)
	require.Equal(t, "gantt-quarter-2026-10-01", month.Periods[0].Anchor)
	require.Equal(t, ganttZoomWeek, month.Columns[0].Level)

	quarter := ganttAxisFor(t, ganttZoomQuarter, from, 12)
	require.Equal(t, "2026", quarter.Periods[0].Label)
	require.Empty(t, quarter.Periods[0].Level, "nothing above the quarter view")
	require.Equal(t, "Q4", quarter.Columns[0].Short)
	require.Equal(t, ganttZoomMonth, quarter.Columns[0].Level)
	require.Equal(t, "gantt-quarter-2026-10-01", quarter.Columns[0].Anchor)
	require.Equal(t, "gantt-year-2026-01-01", quarter.Periods[0].Anchor)
}

// TestGanttLinks_EveryLinkLandsOnACell checks that, for every start day
// of two years, every header link's fragment is the id of a cell on the
// page it links to. A link that names a missing id opens the page
// scrolled to the far left, which loses the reader's place.
func TestGanttLinks_EveryLinkLandsOnACell(t *testing.T) {
	h := &Handler{}
	first := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	days, links := 0, 0

	for from := first; from.Year() < 2028; from = from.AddDate(0, 0, 1) {
		days++
		views := map[ganttZoom]*leaveGantt{}
		ids := map[ganttZoom]map[string]bool{}
		for _, zoom := range ganttZoomLevels {
			axis := h.ganttBuildAxis(zoom, from, from.AddDate(0, 12, 0))
			gantt := &leaveGantt{Columns: axis.Columns, Periods: axis.Periods}
			gantt.FillPeriodLinks("/page", nil)
			views[zoom] = gantt
			ids[zoom] = map[string]bool{}
			for _, period := range gantt.Periods {
				ids[zoom][period.Anchor] = true
			}
			for _, column := range gantt.Columns {
				ids[zoom][column.Anchor] = true
			}
		}

		for zoom, gantt := range views {
			hrefs := []string{}
			for _, period := range gantt.Periods {
				hrefs = append(hrefs, period.Href)
			}
			for _, column := range gantt.Columns {
				hrefs = append(hrefs, column.Href)
			}
			for _, href := range hrefs {
				if href == "" {
					continue
				}
				links++
				target, fragment, ok := strings.Cut(href, "#")
				require.True(t, ok, "%s: %s has no fragment", from.Format("2006-01-02"), href)
				u, err := url.Parse(target)
				require.NoError(t, err)
				require.True(t, ids[ganttZoom(u.Query().Get("zoom"))][fragment],
					"start %s, %s view: %s names an id that is not on the page it links to",
					from.Format("2006-01-02"), zoom, href)
			}
		}
	}
	require.Equal(t, 730, days, "two years of start days")
	require.Positive(t, links)
}
