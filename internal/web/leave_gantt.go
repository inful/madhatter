package web

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/inful/madhatter/internal/database"
)

// The kinds of bar on the leave Gantt.
const (
	ganttStateLeave      = "leave"
	ganttStateConference = "conference"
	ganttStateWFH        = "wfh"
	ganttStateApproved   = "approved"
	ganttStateProposed   = "proposed"
	ganttStateDenied     = "denied"
	ganttStateCancelled  = "cancelled"
)

// The chart's own arithmetic.
const (
	// ganttDaysPerWeek is how many days a week column covers.
	ganttDaysPerWeek = 7
	// ganttMonthsPerQuarter is how many months a quarter column covers.
	ganttMonthsPerQuarter = 3
	// ganttPercent is the scale the bars are placed on.
	ganttPercent = 100
	// ganttDayWidthRem, ganttWeekWidthRem, ganttMonthWidthRem and
	// ganttQuarterWidthRem are the columns' base widths at each zoom
	// level.
	ganttDayWidthRem     = 1.4
	ganttWeekWidthRem    = 3.1
	ganttMonthWidthRem   = 5.0
	ganttQuarterWidthRem = 12.0
)

// ganttZoom is the unit of the chart's time axis: one column is one
// day, one week, one month or one quarter.
type ganttZoom string

const (
	ganttZoomDay     ganttZoom = "day"
	ganttZoomWeek    ganttZoom = "week"
	ganttZoomMonth   ganttZoom = "month"
	ganttZoomQuarter ganttZoom = "quarter"

	// ganttZoomDefault is the level a page shows when it does not
	// ask for one. It is the week view the chart has always had.
	ganttZoomDefault = ganttZoomWeek
)

// ganttZoomLevels are the levels the chart offers, in the order they
// are shown.
var ganttZoomLevels = []ganttZoom{ganttZoomDay, ganttZoomWeek, ganttZoomMonth, ganttZoomQuarter}

// unit is the level's name on the time axis.
func (z ganttZoom) unit() string {
	switch z {
	case ganttZoomDay, ganttZoomWeek, ganttZoomMonth, ganttZoomQuarter:
		return string(z)
	default:
		return string(ganttZoomDefault)
	}
}

// label is the level's name for the zoom control.
func (z ganttZoom) label() string {
	return strings.ToUpper(z.unit()[:1]) + z.unit()[1:]
}

// baseWidthRem is the width of an average column at this level.
func (z ganttZoom) baseWidthRem() float64 {
	switch z {
	case ganttZoomDay:
		return ganttDayWidthRem
	case ganttZoomWeek:
		return ganttWeekWidthRem
	case ganttZoomMonth:
		return ganttMonthWidthRem
	case ganttZoomQuarter:
		return ganttQuarterWidthRem
	default:
		return ganttWeekWidthRem
	}
}

// parseGanttZoom returns the level, or the default for anything else —
// a bad parameter must never fail the page.
func parseGanttZoom(value string) ganttZoom {
	for _, level := range ganttZoomLevels {
		if string(level) == value {
			return level
		}
	}
	return ganttZoomDefault
}

// ganttZoomCookieName is the cookie that remembers the zoom level the
// reader last chose.
const ganttZoomCookieName = "gantt_zoom"

// ganttZoomCookieMaxAge is how long the remembered level lasts. A
// year: the zoom is a reading preference, not a setting.
const ganttZoomCookieMaxAge = 365 * 24 * 60 * 60

// ganttZoomFor returns the zoom level for a request: the one in the
// query string if there is one, otherwise the one the reader last
// chose, otherwise the default.
//
// The two pages that show the chart — the requests page and the
// approval queue — read the same parameter name, so a zoom click
// carries the level in the URL; the cookie is what the other page
// reads, so a reader who zooms to "month" on one page arrives at the
// other on "month" too.
func ganttZoomFor(r *http.Request) ganttZoom {
	if value := r.URL.Query().Get("zoom"); value != "" {
		return parseGanttZoom(value)
	}
	cookie, err := r.Cookie(ganttZoomCookieName)
	if err != nil {
		return ganttZoomDefault
	}
	return parseGanttZoom(cookie.Value)
}

// rememberGanttZoom stores the zoom level, so the other page that
// shows the same chart starts at the level the reader chose here.
func rememberGanttZoom(w http.ResponseWriter, r *http.Request, zoom ganttZoom) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124 false positive: the cookie carries Secure / HttpOnly / SameSite
		Name:     ganttZoomCookieName,
		Value:    string(zoom),
		Path:     "/",
		HttpOnly: true,
		Secure:   r.TLS != nil || isForwardedHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   ganttZoomCookieMaxAge,
	})
}

// ganttZoomLink is one button of the zoom control.
type ganttZoomLink struct {
	Level  ganttZoom
	Label  string
	Href   string
	Active bool
}

// ganttZoomLinks builds the zoom buttons for a page. The caller says
// which of the page's own query parameters survive a zoom change —
// the queue keeps none, the requests page keeps its status filter.
// Nothing else is carried over: the flash payload that arrives with
// a post-decision redirect must not ride along in a link.
func ganttZoomLinks(path string, current ganttZoom, keep url.Values) []ganttZoomLink {
	links := make([]ganttZoomLink, 0, len(ganttZoomLevels))
	for _, level := range ganttZoomLevels {
		links = append(links, ganttZoomLink{
			Level:  level,
			Label:  level.label(),
			Href:   ganttZoomHref(path, level, keep),
			Active: level == current,
		})
	}
	return links
}

// ganttZoomHref is the page at a level, with the query parameters the
// page keeps.
func ganttZoomHref(path string, level ganttZoom, keep url.Values) string {
	query := url.Values{}
	maps.Copy(query, keep)
	query.Set("zoom", string(level))
	return path + "?" + query.Encode()
}

// FillPeriodLinks gives every period and column that has somewhere to
// go its link: the page at that level, with the page's kept query
// parameters, and a fragment so the click keeps the reader's place.
// A period links up: its own anchor names a column of the coarser
// view. A column links down, to the finer view's column that holds
// its first working day — its own anchor may not exist there, when
// the horizon cuts the last finer column off before the period
// starts. Cells without a level stay plain text.
func (g *leaveGantt) FillPeriodLinks(path string, keep url.Values) {
	for i := range g.Periods {
		if period := &g.Periods[i]; period.Level != "" {
			period.Href = ganttZoomHref(path, period.Level, keep) + "#" + period.Anchor
		}
	}
	for i := range g.Columns {
		if column := &g.Columns[i]; column.Level != "" {
			target := ganttAnchor(column.Level.unit(), ganttPeriodOrigin(column.Level, column.start))
			column.Href = ganttZoomHref(path, column.Level, keep) + "#" + target
		}
	}
}

// ganttBar is one bar on a member's lane.
type ganttBar struct {
	// State is the bar's kind: an absence (leave, conference, WFH) or
	// a request (approved, waiting, declined, withdrawn).
	State string
	// Title is the tooltip on the bar: what it is and the exact dates
	// it covers.
	Title string
	// Left and Width place the bar on the lane, as a percentage of
	// the horizon.
	Left  float64
	Width float64
	// RequestID is set when the bar is a request, so the bar can point
	// at the request.
	RequestID string
}

// ganttPeriod is one cell of the header's first row: the period above
// a run of columns, and where clicking it goes.
type ganttPeriod struct {
	// Label is the cell's text: "W51", "December", "Q4", "2026".
	Label string
	// Title is the tooltip.
	Title string
	// Anchor is the id the cell carries: "gantt-week-2026-12-14".
	Anchor string
	// Level is the zoom the cell links to, empty when the period has
	// nowhere to go.
	Level ganttZoom
	// Href is filled in by the handler, which knows the page.
	Href string
	// First is the 1-based index of the cell's first column, and Span
	// how many columns it covers: the cell sits on the columns' own
	// grid, so it lines up with them exactly.
	First int
	Span  int
}

// ganttColumn is one column of the chart: a period of the axis.
type ganttColumn struct {
	// Label is the period's first day, "2026-12-14".
	Label string
	// Short is the column's main label, "14 Dec".
	Short string
	// Period is the label of the period the column opens, shown when
	// NewPeriod is true.
	Period string
	// NewPeriod is true when the column opens a new period.
	NewPeriod bool
	// Title is the tooltip on the column header.
	Title string
	// Anchor is the id the column header carries: "gantt-day-2026-12-15",
	// the column's level and first day.
	Anchor string
	// Level is the zoom the column header links to: the level below,
	// empty at the day level.
	Level ganttZoom
	// Href is filled in by the handler, which knows the page.
	Href string
	// Today is true on the first column: the axis starts today, or on
	// the next working day when today is not one.
	Today bool
	// OnSite is the smallest on-site headcount of the column's days.
	OnSite int
	// Pending is the most requests that were waiting for a decision on
	// any one day of the column.
	Pending int
	// BelowFloor is true when approving the requests waiting in the
	// column would take it under the floor.
	BelowFloor bool
	// Left and Width place the column on the axis, as a percentage
	// of it.
	Left  float64
	Width float64
	// Days is how many working days the column shows.
	Days int
	// First and Last are 0-based indexes into the axis's working days.
	First int
	Last  int

	// start and end bound the days the column shows.
	start time.Time
	end   time.Time
}

// ganttAxis is the chart's time axis: the working days from today to
// the end of the horizon, cut into columns.
//
// The axis counts working days only. Weekends and public holidays are
// not days the team works, so they are not days on the chart — the
// same set of days the planning board shows.
type ganttAxis struct {
	// Start is the first working day on the axis.
	Start time.Time
	// Days is the number of working days on the axis.
	Days int
	// Columns are the columns, in date order.
	Columns []ganttColumn
	// Periods are the cells above the columns, in date order.
	Periods []ganttPeriod
	// workingDays are the days the axis counts, in date order.
	workingDays []time.Time
	// before maps a calendar date to the number of working days that
	// precede it on the axis. Every calendar day in the range is in
	// it, so a date that is not a working day still lands on the axis
	// — at the next working day.
	before map[string]int
	// working holds the dates the axis counts.
	working map[string]bool
}

// End is the axis's last working day.
func (a ganttAxis) End() time.Time {
	if len(a.workingDays) == 0 {
		return a.Start
	}
	return a.workingDays[len(a.workingDays)-1]
}

// offset is the number of working days that precede a date on the
// axis. A date outside the range lands on the nearest end.
func (a ganttAxis) offset(date string) int {
	if n, ok := a.before[date]; ok {
		return n
	}
	if date <= a.Start.Format("2006-01-02") {
		return 0
	}
	return a.Days
}

// ganttRow is one member's lane.
type ganttRow struct {
	MemberID   string
	MemberName string
	// Bars holds the member's absences and requests, in date order.
	Bars []ganttBar
}

// leaveGantt is the whole chart: the columns of the horizon, the
// coverage over them, and one lane per member.
type leaveGantt struct {
	// Columns are the periods of the axis, in date order.
	Columns []ganttColumn
	// Periods are the header's first row, over the columns.
	Periods []ganttPeriod
	// Zoom is the level the columns are cut at, and Unit its name.
	Zoom ganttZoom
	Unit string
	// ZoomLevels are the buttons of the zoom control.
	ZoomLevels []ganttZoomLink
	// TrackWidth is the width of the track in rem, and ColumnTemplate
	// the CSS grid template that gives each column its share of it.
	TrackWidth     string
	ColumnTemplate string
	// Rows are the member lanes.
	Rows []ganttRow
	// Floor is the minimum on-site headcount the team keeps.
	Floor int
	// From and To bound the horizon the chart covers.
	From string
	To   string
	// LinkPrefix is put in front of a request id to make the link on
	// its bar — the anchor of the request on the page.
	LinkPrefix string
}

// buildLeaveGantt assembles the leave Gantt: the columns of the
// planning horizon, the on-site headcount over them, and one bar per
// absence and per request on each member's lane.
//
// It is the planning board's data, drawn wider: the same team, the
// same leave, the same day states and the same on-site floor, seen
// across the whole horizon instead of one month. The requests are the
// ones the caller is showing, so the chart and the list below it never
// disagree about which requests are in view.
//
// The coverage band counts reality. A request is not an absence until
// an admin approves it, so the band shows what the team looks like
// today and flags the columns the requests would thin out.
func (h *Handler) buildLeaveGantt(ctx context.Context, requests []database.LeaveProposal, zoom ganttZoom) (*leaveGantt, error) {
	from, horizonEnd := h.ganttRange()

	// The board's own inputs: the team, the approved leave, the
	// approved WFH days and the requests waiting for an answer.
	inputs, err := h.loadPlanningInputs(ctx, from, horizonEnd)
	if err != nil {
		return nil, err
	}

	return h.buildLeaveGanttFrom(inputs, from, horizonEnd, requests, "request-", zoom)
}

// ganttRange returns the board's range: today to the planning
// horizon.
func (h *Handler) ganttRange() (time.Time, time.Time) {
	today := time.Now().UTC()
	from := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	return from, from.AddDate(0, h.leavePlanningHorizonMonths(), 0)
}

// buildLeaveGanttFrom draws the board from presence the caller has
// already loaded.
//
// The queue loads the presence once: the board and the guidance walk
// the same team, the same leave and the same requests, and the page
// read all four tables twice.
func (h *Handler) buildLeaveGanttFrom(inputs planningInputs, from, horizonEnd time.Time, requests []database.LeaveProposal, linkPrefix string, zoom ganttZoom) (*leaveGantt, error) {
	axis := h.ganttBuildAxis(zoom, from, horizonEnd)
	floor := h.minOnsiteCount(inputs.members)
	columns := ganttCoverageBand(inputs, axis, floor)

	gantt := &leaveGantt{
		Columns:        columns,
		Periods:        axis.Periods,
		Zoom:           zoom,
		Unit:           zoom.unit(),
		TrackWidth:     fmt.Sprintf("%.2f", zoom.baseWidthRem()*float64(len(columns))),
		ColumnTemplate: ganttColumnTemplate(columns),
		Floor:          floor,
		From:           axis.Start.Format("2006-01-02"),
		To:             axis.End().Format("2006-01-02"),
		LinkPrefix:     linkPrefix,
		Rows:           ganttLanes(inputs.members, ganttBars(inputs, requests, axis)),
	}
	return gantt, nil
}

// ganttCoverageBand is the row of columns over the chart: the on-site
// headcount of each column, and the columns the requests waiting for
// an admin would take under the floor.
func ganttCoverageBand(inputs planningInputs, axis ganttAxis, floor int) []ganttColumn {
	columns := slices.Clone(axis.Columns)
	for i := range columns {
		column := &columns[i]
		column.OnSite, column.Pending, column.BelowFloor = ganttColumnCoverage(inputs, column, axis, floor)
	}
	return columns
}

// ganttColumnCoverage counts the column's days: the smallest on-site
// headcount, the most requests waiting on any one day, and whether
// approving the requests waiting on some day would take it under the
// floor.
func ganttColumnCoverage(inputs planningInputs, column *ganttColumn, axis ganttAxis, floor int) (lowest, mostWaiting int, dips bool) {
	lowest = -1
	for _, d := range axis.workingDays[column.First : column.Last+1] {
		day := buildLeaveDayStates(inputs.members, inputs.leaves, inputs.wfh, inputs.proposals, d.Format("2006-01-02"))
		waiting := len(day.pending)
		if lowest < 0 || day.onSite < lowest {
			lowest = day.onSite
		}
		mostWaiting = max(mostWaiting, waiting)
		if day.onSite-waiting < floor {
			dips = true
		}
	}
	return max(lowest, 0), mostWaiting, dips
}

// ganttBars is every bar of the chart, keyed by member.
func ganttBars(inputs planningInputs, requests []database.LeaveProposal, axis ganttAxis) map[string][]ganttBar {
	bars := make(map[string][]ganttBar, len(inputs.members))
	drawn := ganttRequestBars(bars, requests, axis)

	for i := range inputs.leaves {
		leave := &inputs.leaves[i]
		// A leave that came from a request already drawn is that
		// request's bar, not a second one.
		if leave.SourceProposalID != "" && drawn[leave.SourceProposalID] {
			continue
		}
		state, what := ganttStateLeave, "On leave"
		if leave.LeaveType == database.LeaveTypeConference {
			state, what = ganttStateConference, "At a conference"
		}
		addGanttBar(bars, leave.MemberID, ganttBar{
			State: state,
			Title: ganttTitle(what, leave.StartDate, leave.EndDate),
			Left:  ganttLeft(leave.StartDate.Format("2006-01-02"), axis),
			Width: ganttWidth(leave.StartDate.Format("2006-01-02"), leave.EndDate.Format("2006-01-02"), axis),
		})
	}

	for i := range inputs.wfh {
		wfh := &inputs.wfh[i]
		// Only the approved rows are drawn: a day the member withdrew
		// or had denied is not a day they are at home.
		if wfh.Status != database.WFHStatusApproved {
			continue
		}
		day, err := time.Parse("2006-01-02", wfh.Date)
		if err != nil {
			continue
		}
		addGanttBar(bars, wfh.MemberID, ganttBar{
			State: ganttStateWFH,
			Title: ganttTitle("WFH", day, day),
			Left:  ganttLeft(wfh.Date, axis),
			Width: ganttWidth(wfh.Date, wfh.Date, axis),
		})
	}
	return bars
}

// ganttRequestBars draws a bar for every request in view and returns
// the ids it drew.
func ganttRequestBars(bars map[string][]ganttBar, requests []database.LeaveProposal, axis ganttAxis) map[string]bool {
	drawn := make(map[string]bool, len(requests))
	for i := range requests {
		request := &requests[i]
		state, ok := ganttRequestState(request.Status)
		if !ok {
			continue
		}
		first, err := time.Parse("2006-01-02", request.StartDate)
		if err != nil {
			continue
		}
		last, err := time.Parse("2006-01-02", request.EndDate)
		if err != nil {
			continue
		}
		drawn[request.ID] = true
		addGanttBar(bars, request.MemberID, ganttBar{
			State:     state,
			Title:     ganttTitle(ganttRequestWhat(state), first, last),
			Left:      ganttLeft(request.StartDate, axis),
			Width:     ganttWidth(request.StartDate, request.EndDate, axis),
			RequestID: request.ID,
		})
	}
	return drawn
}

// ganttLanes is one lane per member, with the bars in date order.
func ganttLanes(members []database.TeamMember, bars map[string][]ganttBar) []ganttRow {
	rows := make([]ganttRow, 0, len(members))
	for i := range members {
		member := &members[i]
		lane := bars[member.ID]
		sort.SliceStable(lane, func(a, b int) bool { return lane[a].Left < lane[b].Left })
		rows = append(rows, ganttRow{
			MemberID:   member.ID,
			MemberName: member.Name,
			Bars:       lane,
		})
	}
	return rows
}

// addGanttBar puts a bar on a member's lane, dropping the ones that
// fall outside the horizon.
func addGanttBar(bars map[string][]ganttBar, memberID string, bar ganttBar) {
	if bar.Width <= 0 {
		return
	}
	bars[memberID] = append(bars[memberID], bar)
}

// ganttRequestState is the bar state for a request's status, and
// false for a status the chart does not draw.
func ganttRequestState(status string) (string, bool) {
	switch status {
	case database.LeaveProposalStatusApproved:
		return ganttStateApproved, true
	case database.LeaveProposalStatusProposed:
		return ganttStateProposed, true
	case database.LeaveProposalStatusDenied:
		return ganttStateDenied, true
	case database.LeaveProposalStatusCancelled:
		return ganttStateCancelled, true
	default:
		return "", false
	}
}

// ganttRequestWhat is the wording on a request's bar.
func ganttRequestWhat(state string) string {
	switch state {
	case ganttStateApproved:
		return "Leave approved"
	case ganttStateProposed:
		return "Leave requested — waiting for a decision"
	case ganttStateDenied:
		return "Leave declined"
	default:
		return "Leave withdrawn"
	}
}

// ganttTitle is the tooltip on a bar: what it is and the dates.
func ganttTitle(what string, first, last time.Time) string {
	if first.Equal(last) {
		return fmt.Sprintf("%s: %s", what, first.Format("2006-01-02"))
	}
	return fmt.Sprintf("%s: %s – %s", what, first.Format("2006-01-02"), last.Format("2006-01-02"))
}

// ganttLeft is where a bar starts on the axis, as a percentage of it.
func ganttLeft(day string, axis ganttAxis) float64 {
	if axis.Days == 0 {
		return 0
	}
	return float64(axis.offset(day)) / float64(axis.Days) * ganttPercent
}

// ganttWidth is how wide a bar is, as a percentage of the axis.
//
// The bar covers its last day too. A day that is not a working day is
// covered by the last working day before it, so a leave that ends on a
// Saturday ends on the chart's Friday.
//
// shortcut: an absence that falls entirely on non-working days — a
// single public holiday, say — has no column to sit in, so its bar
// has no width and does not appear. The request itself is still in
// the list below the chart. Give it a column when the chart ever
// grows a band for days the team does not work.
func ganttWidth(first, last string, axis ganttAxis) float64 {
	if axis.Days == 0 {
		return 0
	}
	from := axis.offset(first)
	to := axis.offset(last)
	if axis.working[last] {
		to++
	}
	length := to - from
	if length <= 0 {
		return 0
	}
	return float64(length) / float64(axis.Days) * ganttPercent
}

// ganttBuildAxis cuts the working days from today to the horizon's
// end into columns.
//
// The axis is the sequence of working days: weekends and public
// holidays are not days the team works, so they are not days on the
// chart. A column is a period of that axis — one working day at the
// day level, that week's working days at the week level — and a column
// is as wide as the working days it shows, so a bar drawn to the day
// lines up with the column edges.
func (h *Handler) ganttBuildAxis(zoom ganttZoom, from, horizonEnd time.Time) ganttAxis {
	axis := ganttAxis{
		before:  make(map[string]int),
		working: make(map[string]bool),
	}

	// Every calendar day gets its place on the axis: the working ones
	// count, and the others land on the next working day, so a bar
	// that starts on a Saturday still starts on the chart.
	count := 0
	for d := from; !d.After(horizonEnd); d = d.AddDate(0, 0, 1) {
		key := d.Format("2006-01-02")
		axis.before[key] = count
		if h.isNonBusinessDay(d) {
			continue
		}
		axis.working[key] = true
		axis.workingDays = append(axis.workingDays, d)
		count++
	}
	axis.Days = count
	if count == 0 {
		return axis
	}
	axis.Start = axis.workingDays[0]

	// The columns: consecutive working days that share a period.
	previousOrigin, previousPeriod := "", ""
	for i, day := range axis.workingDays {
		origin := ganttPeriodOrigin(zoom, day)
		if originKey := origin.Format("2006-01-02"); originKey != previousOrigin {
			column := ganttPeriodLabels(zoom, origin)
			column.NewPeriod = len(axis.Columns) == 0 || ganttPeriodKey(zoom, column) != previousPeriod
			// The first column is where the reader stands: the axis
			// starts today, or on the next working day when today is
			// not one.
			column.Today = len(axis.Columns) == 0
			column.First = i
			column.start = day
			axis.Columns = append(axis.Columns, column)
			previousOrigin = originKey
			previousPeriod = ganttPeriodKey(zoom, column)
		}
		column := &axis.Columns[len(axis.Columns)-1]
		column.Last = i
		column.end = day
		column.Days = column.Last - column.First + 1
	}

	for i := range axis.Columns {
		column := &axis.Columns[i]
		column.Left = float64(column.First) / float64(axis.Days) * ganttPercent
		column.Width = float64(column.Days) / float64(axis.Days) * ganttPercent
	}
	axis.Periods = ganttBuildPeriods(zoom, axis.Columns)
	return axis
}

// ganttBuildPeriods groups the columns by the period above them: the
// next coarser level's period of the column's first working day.
// Consecutive columns that share one period are one cell, as wide as
// the columns it spans.
func ganttBuildPeriods(zoom ganttZoom, columns []ganttColumn) []ganttPeriod {
	var periods []ganttPeriod
	previous := ""
	for i := range columns {
		column := &columns[i]
		period := ganttPeriodAbove(zoom, column.start)
		if period.Anchor != previous {
			period.First = i + 1
			periods = append(periods, period)
			previous = period.Anchor
		}
		periods[len(periods)-1].Span++
	}
	return periods
}

// ganttPeriodAbove is the period over a day at a zoom level: the week
// over a day, the month over a week, the quarter over a month and the
// year over a quarter. Its First and Span are the caller's to fill.
func ganttPeriodAbove(zoom ganttZoom, day time.Time) ganttPeriod {
	var (
		origin time.Time
		period ganttPeriod
		unit   = "year"
	)
	switch zoom {
	case ganttZoomDay:
		origin = ganttPeriodOrigin(ganttZoomWeek, day)
		period.Label = ganttWeekLabel(origin)
		period.Title = "Week of " + origin.Format("Monday 2 January 2006")
		period.Level = ganttZoomWeek
	case ganttZoomWeek:
		origin = ganttPeriodOrigin(ganttZoomMonth, day)
		period.Label = origin.Format("January")
		period.Title = origin.Format("January 2006")
		period.Level = ganttZoomMonth
	case ganttZoomMonth:
		origin = ganttPeriodOrigin(ganttZoomQuarter, day)
		period.Label = fmt.Sprintf("Q%d", ganttQuarter(origin))
		period.Title = fmt.Sprintf("Quarter %d of %d", ganttQuarter(origin), origin.Year())
		period.Level = ganttZoomQuarter
	case ganttZoomQuarter:
		origin = time.Date(day.Year(), time.January, 1, 0, 0, 0, 0, time.UTC)
		period.Label = origin.Format("2006")
		period.Title = period.Label
	}
	if period.Level != "" {
		unit = period.Level.unit()
	}
	period.Anchor = ganttAnchor(unit, origin)
	return period
}

// ganttAnchor is the id of the period of a level that starts on a day.
// The level is in the id because a period cell and a column cell can
// start on the same day. The same period has the same id at every zoom,
// so a cell's id is also the fragment its link carries.
func ganttAnchor(unit string, origin time.Time) string {
	return "gantt-" + unit + "-" + origin.Format("2006-01-02")
}

// ganttWeekLabel is the ISO week of a day, "W51".
func ganttWeekLabel(day time.Time) string {
	_, week := day.ISOWeek()
	return fmt.Sprintf("W%02d", week)
}

// ganttQuarter is the quarter of the year a day falls in.
func ganttQuarter(day time.Time) int {
	return (int(day.Month())-1)/ganttMonthsPerQuarter + 1
}

// ganttPeriodKey is the period a column's label belongs to: a column
// that opens a new one carries a new label. The month's name is not
// unique across years, so the day and week levels key on the year and
// the month.
func ganttPeriodKey(zoom ganttZoom, column ganttColumn) string {
	switch zoom {
	case ganttZoomDay, ganttZoomWeek:
		return column.Label[:7]
	case ganttZoomMonth, ganttZoomQuarter:
		return column.Period
	}
	return column.Period
}

// ganttPeriodOrigin is the first day of the period that holds a day.
func ganttPeriodOrigin(zoom ganttZoom, day time.Time) time.Time {
	switch zoom {
	case ganttZoomWeek:
		return day.AddDate(0, 0, -((int(day.Weekday()) + ganttDaysPerWeek - 1) % ganttDaysPerWeek))
	case ganttZoomMonth:
		return time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, time.UTC)
	case ganttZoomQuarter:
		quarterStart := (int(day.Month())-1)/ganttMonthsPerQuarter*ganttMonthsPerQuarter + 1
		return time.Date(day.Year(), time.Month(quarterStart), 1, 0, 0, 0, 0, time.UTC)
	case ganttZoomDay:
	}
	return day
}

// ganttPeriodLabels is the labels of the period that starts on origin.
func ganttPeriodLabels(zoom ganttZoom, origin time.Time) ganttColumn {
	column := ganttColumn{Label: origin.Format("2006-01-02"), Anchor: ganttAnchor(zoom.unit(), origin)}
	switch zoom {
	case ganttZoomWeek:
		column.Level = ganttZoomDay
		column.Short = ganttWeekLabel(origin)
		column.Period = origin.Format("January")
		column.Title = "Week of " + origin.Format("Monday 2 January 2006")
	case ganttZoomMonth:
		column.Level = ganttZoomWeek
		column.Short = origin.Format("Jan")
		column.Period = origin.Format("2006")
		column.Title = origin.Format("January 2006")
	case ganttZoomQuarter:
		column.Level = ganttZoomMonth
		quarter := ganttQuarter(origin)
		column.Short = fmt.Sprintf("Q%d", quarter)
		column.Period = origin.Format("2006")
		column.Title = fmt.Sprintf("Quarter %d of %d", quarter, origin.Year())
	case ganttZoomDay:
		column.Short = origin.Format("2")
		column.Period = origin.Format("Jan")
		column.Title = origin.Format("Monday 2 January 2006")
	}
	return column
}

// ganttColumnTemplate is the CSS grid-template-columns value that
// gives each column its share of the axis: one repeat when the columns
// are all the same width, one percentage each otherwise.
func ganttColumnTemplate(columns []ganttColumn) string {
	if len(columns) == 0 {
		return ""
	}
	total, uniform := 0, true
	for i := range columns {
		total += columns[i].Days
		uniform = uniform && columns[i].Days == columns[0].Days
	}
	share := func(days int) string {
		return fmt.Sprintf("%.6f%%", float64(days)/float64(total)*ganttPercent)
	}
	if uniform {
		return fmt.Sprintf("repeat(%d, %s)", len(columns), share(columns[0].Days))
	}
	parts := make([]string, len(columns))
	for i := range columns {
		parts[i] = share(columns[i].Days)
	}
	return strings.Join(parts, " ")
}
