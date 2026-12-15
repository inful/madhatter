package web

import (
	"context"
	"fmt"
	"maps"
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
	// ganttHoursPerDay divides a duration into whole days.
	ganttHoursPerDay = 24
	// ganttPercent is the scale the bars are placed on.
	ganttPercent = 100
	// ganttDayWidthRem, ganttWeekWidthRem, ganttMonthWidthRem,
	// ganttQuarterWidthRem and ganttYearWidthRem are the columns'
	// base widths at each zoom level.
	ganttDayWidthRem     = 1.4
	ganttWeekWidthRem    = 3.1
	ganttMonthWidthRem   = 5.0
	ganttQuarterWidthRem = 12.0
	ganttYearWidthRem    = 24.0
)

// ganttZoom is the unit of the chart's time axis: one column is one
// day, one week, one month, one quarter or one year.
type ganttZoom string

const (
	ganttZoomDay     ganttZoom = "day"
	ganttZoomWeek    ganttZoom = "week"
	ganttZoomMonth   ganttZoom = "month"
	ganttZoomQuarter ganttZoom = "quarter"
	ganttZoomYear    ganttZoom = "year"

	// ganttZoomDefault is the level a page shows when it does not
	// ask for one. It is the week view the chart has always had.
	ganttZoomDefault = ganttZoomWeek
)

// ganttZoomLevels are the levels the chart offers, in the order they
// are shown.
var ganttZoomLevels = []ganttZoom{ganttZoomDay, ganttZoomWeek, ganttZoomMonth, ganttZoomQuarter, ganttZoomYear}

// unit is the level's name on the time axis.
func (z ganttZoom) unit() string {
	switch z {
	case ganttZoomDay, ganttZoomWeek, ganttZoomMonth, ganttZoomQuarter, ganttZoomYear:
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
	case ganttZoomYear:
		return ganttYearWidthRem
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
		query := url.Values{}
		maps.Copy(query, keep)
		query.Set("zoom", string(level))
		links = append(links, ganttZoomLink{
			Level:  level,
			Label:  level.label(),
			Href:   path + "?" + query.Encode(),
			Active: level == current,
		})
	}
	return links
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

// ganttColumn is one column of the chart: a period of the axis.
type ganttColumn struct {
	// Label is the period's first day, "2026-12-14".
	Label string
	// Short is the column's main label, "14 Dec".
	Short string
	// Period is the label of the period the column opens, shown when
	// NewPeriod is true. The year level has none.
	Period string
	// NewPeriod is true when the column opens a new period.
	NewPeriod bool
	// Title is the tooltip on the column header.
	Title string
	// Today is true when the column covers today.
	Today bool
	// OnSite is the smallest on-site headcount of the column's days.
	OnSite int
	// Pending is the most requests that were waiting for an admin on
	// any one day of the column.
	Pending int
	// BelowFloor is true when approving the requests waiting in the
	// column would take it under the floor.
	BelowFloor bool
	// Left and Width place the column on the axis, as a percentage
	// of it.
	Left  float64
	Width float64
	// Days is how many days the column covers.
	Days int

	// start and end bound the days the column shows.
	start time.Time
	end   time.Time
}

// ganttAxis is the chart's time axis: the days from today to the end
// of the horizon, cut into columns.
type ganttAxis struct {
	Start   time.Time
	Days    int
	Columns []ganttColumn
}

// End is the axis's last day.
func (a ganttAxis) End() time.Time {
	return a.Start.AddDate(0, 0, a.Days-1)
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
func (h *Handler) buildLeaveGantt(ctx context.Context, requests []database.LeaveProposal, linkPrefix string, zoom ganttZoom) (*leaveGantt, error) {
	today := time.Now().UTC()
	from := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	horizonEnd := from.AddDate(0, h.leavePlanningHorizonMonths(), 0)

	// The board's own inputs: the team, the approved leave, the
	// approved WFH days and the requests waiting for an answer.
	inputs, err := h.loadPlanningInputs(ctx, from, horizonEnd)
	if err != nil {
		return nil, err
	}

	axis := ganttBuildAxis(zoom, from, horizonEnd)
	floor := h.minOnsiteCount(len(inputs.members))
	columns := ganttCoverageBand(inputs, axis, floor)

	gantt := &leaveGantt{
		Columns:        columns,
		Zoom:           zoom,
		Unit:           zoom.unit(),
		TrackWidth:     fmt.Sprintf("%.2f", zoom.baseWidthRem()*float64(len(columns))),
		ColumnTemplate: ganttColumnTemplate(columns),
		Floor:          floor,
		From:           axis.Start.Format("2006-01-02"),
		To:             axis.End().Format("2006-01-02"),
		LinkPrefix:     linkPrefix,
		Rows:           ganttLanes(inputs.members, ganttBars(inputs, requests, axis.Start, axis.Days)),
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
		column.OnSite, column.Pending, column.BelowFloor = ganttColumnCoverage(inputs, column, floor)
	}
	return columns
}

// ganttColumnCoverage counts the column's days: the smallest on-site
// headcount, the most requests waiting on any one day, and whether
// approving the requests waiting on some day would take it under the
// floor.
func ganttColumnCoverage(inputs planningInputs, column *ganttColumn, floor int) (lowest, mostWaiting int, dips bool) {
	lowest = -1
	for d := column.start; !d.After(column.end); d = d.AddDate(0, 0, 1) {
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
func ganttBars(inputs planningInputs, requests []database.LeaveProposal, start time.Time, days int) map[string][]ganttBar {
	bars := make(map[string][]ganttBar, len(inputs.members))
	drawn := ganttRequestBars(bars, requests, start, days)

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
			Left:  ganttLeft(leave.StartDate, start, days),
			Width: ganttWidth(leave.StartDate, leave.EndDate, start, days),
		})
	}

	for i := range inputs.wfh {
		wfh := &inputs.wfh[i]
		day, err := time.Parse("2006-01-02", wfh.Date)
		if err != nil {
			continue
		}
		addGanttBar(bars, wfh.MemberID, ganttBar{
			State: ganttStateWFH,
			Title: ganttTitle("Working from home", day, day),
			Left:  ganttLeft(day, start, days),
			Width: ganttWidth(day, day, start, days),
		})
	}
	return bars
}

// ganttRequestBars draws a bar for every request in view and returns
// the ids it drew.
func ganttRequestBars(bars map[string][]ganttBar, requests []database.LeaveProposal, start time.Time, days int) map[string]bool {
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
			Left:      ganttLeft(first, start, days),
			Width:     ganttWidth(first, last, start, days),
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
		return "Leave requested — waiting for an admin"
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

// ganttLeft is where a bar starts, as a percentage of the horizon.
func ganttLeft(day, start time.Time, days int) float64 {
	offset := max(int(day.Sub(start).Hours()/ganttHoursPerDay), 0)
	return float64(offset) / float64(days) * ganttPercent
}

// ganttWidth is how wide a bar is, as a percentage of the horizon.
// The bar covers its last day too.
func ganttWidth(first, last, start time.Time, days int) float64 {
	from := int(first.Sub(start).Hours() / ganttHoursPerDay)
	to := max(int(last.Sub(start).Hours()/ganttHoursPerDay), from)
	length := to - from + 1
	if from < 0 {
		length += from
	}
	if to >= days {
		length -= to - days + 1
	}
	if length <= 0 {
		return 0
	}
	return float64(length) / float64(days) * ganttPercent
}

// ganttBuildAxis cuts the days from today to the horizon's end into
// calendar-period columns. The first and the last column are clipped to
// that range, and a column is as wide as the days it shows, so a bar
// drawn to the day lines up with the column edges.
func ganttBuildAxis(zoom ganttZoom, from, horizonEnd time.Time) ganttAxis {
	total := int(horizonEnd.Sub(from).Hours()/ganttHoursPerDay) + 1
	axis := ganttAxis{Start: from, Days: total}

	previousKey := ""
	offset := 0
	for origin := ganttPeriodOrigin(zoom, from); !origin.After(horizonEnd); {
		next := ganttPeriodNext(zoom, origin)
		start := origin
		if start.Before(from) {
			start = from
		}
		end := next.AddDate(0, 0, -1)
		if end.After(horizonEnd) {
			end = horizonEnd
		}
		days := int(end.Sub(start).Hours()/ganttHoursPerDay) + 1

		column := ganttPeriodLabels(zoom, origin)
		key := column.Period
		if zoom == ganttZoomDay || zoom == ganttZoomWeek {
			// The month's name is not unique across years.
			key = origin.Format("2006-01")
		}
		column.NewPeriod = len(axis.Columns) == 0 || key != previousKey
		column.Today = !from.Before(start) && !from.After(end)
		column.Left = float64(offset) / float64(total) * ganttPercent
		column.Width = float64(days) / float64(total) * ganttPercent
		column.Days = days
		column.start = start
		column.end = end
		axis.Columns = append(axis.Columns, column)

		previousKey = key
		offset += days
		origin = next
	}
	return axis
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
	case ganttZoomYear:
		return time.Date(day.Year(), time.January, 1, 0, 0, 0, 0, time.UTC)
	case ganttZoomDay:
	}
	return day
}

// ganttPeriodNext is the first day of the period after the one that
// starts on origin. The month, quarter and year levels go through
// time.Date: AddDate on the 31st would overflow into the month after.
func ganttPeriodNext(zoom ganttZoom, origin time.Time) time.Time {
	switch zoom {
	case ganttZoomWeek:
		return origin.AddDate(0, 0, ganttDaysPerWeek)
	case ganttZoomMonth:
		return time.Date(origin.Year(), origin.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	case ganttZoomQuarter:
		return time.Date(origin.Year(), origin.Month()+ganttMonthsPerQuarter, 1, 0, 0, 0, 0, time.UTC)
	case ganttZoomYear:
		return time.Date(origin.Year()+1, time.January, 1, 0, 0, 0, 0, time.UTC)
	case ganttZoomDay:
	}
	return origin.AddDate(0, 0, 1)
}

// ganttPeriodLabels is the labels of the period that starts on origin.
func ganttPeriodLabels(zoom ganttZoom, origin time.Time) ganttColumn {
	column := ganttColumn{Label: origin.Format("2006-01-02")}
	switch zoom {
	case ganttZoomWeek:
		column.Short = origin.Format("2 Jan")
		column.Period = origin.Format("January")
		column.Title = "Week of " + origin.Format("Monday 2 January 2006")
	case ganttZoomMonth:
		column.Short = origin.Format("Jan")
		column.Period = origin.Format("2006")
		column.Title = origin.Format("January 2006")
	case ganttZoomQuarter:
		quarter := (int(origin.Month())-1)/ganttMonthsPerQuarter + 1
		column.Short = fmt.Sprintf("Q%d", quarter)
		column.Period = origin.Format("2006")
		column.Title = fmt.Sprintf("Quarter %d of %d", quarter, origin.Year())
	case ganttZoomYear:
		column.Short = origin.Format("2006")
		column.Title = column.Short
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
