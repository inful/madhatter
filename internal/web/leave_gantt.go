package web

import (
	"context"
	"fmt"
	"maps"
	"net/url"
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

// ganttZoomLinks builds the zoom buttons for a page. The page's own
// query parameters are kept, so a status filter survives a zoom
// change.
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

// ganttWeek is one column of the Gantt: a week of the horizon.
type ganttWeek struct {
	// Label is the week's start date, "2026-12-14".
	Label string
	// Short is the same date in short form, "14 Dec".
	Short string
	// Month is the month the week starts in, "December".
	Month string
	// NewMonth is true when the week opens a new month.
	NewMonth bool
	// OnSite is the smallest on-site headcount of the week.
	OnSite int
	// Pending is the most requests that were waiting for an admin on
	// any one day of the week.
	Pending int
	// BelowFloor is true when approving the requests waiting that
	// week would take it under the floor.
	BelowFloor bool

	// start and end bound the week.
	start time.Time
	end   time.Time
}

// ganttRow is one member's lane.
type ganttRow struct {
	MemberID   string
	MemberName string
	// Bars holds the member's absences and requests, in date order.
	Bars []ganttBar
}

// leaveGantt is the whole chart: the weeks of the horizon, the
// coverage over them, and one lane per member.
type leaveGantt struct {
	// Weeks are the columns, in date order.
	Weeks []ganttWeek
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

// buildLeaveGantt assembles the leave Gantt: the weeks of the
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
// today and flags the weeks the requests would thin out.
func (h *Handler) buildLeaveGantt(ctx context.Context, requests []database.LeaveProposal, linkPrefix string) (*leaveGantt, error) {
	today := time.Now().UTC()
	from := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	horizonEnd := from.AddDate(0, h.leavePlanningHorizonMonths(), 0)

	// The board's own inputs: the team, the approved leave, the
	// approved WFH days and the requests waiting for an answer.
	inputs, err := h.loadPlanningInputs(ctx, from, horizonEnd)
	if err != nil {
		return nil, err
	}

	start, days, weeks := ganttHorizon(from, horizonEnd)
	floor := h.minOnsiteCount(len(inputs.members))

	gantt := &leaveGantt{
		Floor:      floor,
		From:       from.Format("2006-01-02"),
		To:         horizonEnd.Format("2006-01-02"),
		LinkPrefix: linkPrefix,
		Weeks:      ganttCoverageBand(inputs, from, horizonEnd, floor, weeks),
		Rows:       ganttLanes(inputs.members, ganttBars(inputs, requests, start, days)),
	}
	return gantt, nil
}

// ganttHorizon is where the chart starts, how many days it covers and
// the weeks it is cut into.
//
// The chart starts on the Monday of this week, so the week grid and
// the day bars line up.
func ganttHorizon(from, horizonEnd time.Time) (time.Time, int, []ganttWeek) {
	start := from
	for start.Weekday() != time.Monday {
		start = start.AddDate(0, 0, -1)
	}
	dayCount := int(horizonEnd.Sub(start).Hours()/ganttHoursPerDay) + 1
	weekCount := (dayCount + ganttDaysPerWeek - 1) / ganttDaysPerWeek
	totalDays := weekCount * ganttDaysPerWeek
	return start, totalDays, ganttWeeks(start, weekCount)
}

// ganttCoverageBand is the row of week columns over the chart: the
// on-site headcount of each week, and the weeks the requests waiting
// for an admin would take under the floor.
func ganttCoverageBand(inputs planningInputs, from, horizonEnd time.Time, floor int, weeks []ganttWeek) []ganttWeek {
	// For every day of the horizon, who is in the office and who is
	// waiting for an answer.
	onSite := make(map[string]int)
	waiting := make(map[string]int)
	for d := from; !d.After(horizonEnd); d = d.AddDate(0, 0, 1) {
		dateStr := d.Format("2006-01-02")
		day := buildLeaveDayStates(inputs.members, inputs.leaves, inputs.wfh, inputs.proposals, dateStr)
		onSite[dateStr] = day.onSite
		waiting[dateStr] = len(day.pending)
	}

	for i := range weeks {
		week := &weeks[i]
		lowest, mostWaiting, dips := -1, 0, false
		for d := week.start; !d.After(week.end); d = d.AddDate(0, 0, 1) {
			dateStr := d.Format("2006-01-02")
			count, known := onSite[dateStr]
			if !known {
				// Before today: nothing to count.
				continue
			}
			if lowest < 0 || count < lowest {
				lowest = count
			}
			if waiting[dateStr] > mostWaiting {
				mostWaiting = waiting[dateStr]
			}
			// Would the week fall under the floor if the requests
			// waiting that day were approved?
			if count-waiting[dateStr] < floor {
				dips = true
			}
		}
		if lowest < 0 {
			lowest = 0
		}
		week.OnSite = lowest
		week.Pending = mostWaiting
		week.BelowFloor = dips
	}
	return weeks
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

// ganttWeeks splits the horizon into the weeks it covers.
func ganttWeeks(start time.Time, count int) []ganttWeek {
	weeks := make([]ganttWeek, 0, count)
	previous := time.Time{}
	for i := range count {
		begin := start.AddDate(0, 0, i*ganttDaysPerWeek)
		newMonth := !previous.IsZero() && previous.Month() != begin.Month()
		previous = begin
		weeks = append(weeks, ganttWeek{
			Label:    begin.Format("2006-01-02"),
			Short:    begin.Format("2 Jan"),
			Month:    begin.Format("January"),
			NewMonth: newMonth,
			start:    begin,
			end:      begin.AddDate(0, 0, ganttDaysPerWeek-1),
		})
	}
	return weeks
}
