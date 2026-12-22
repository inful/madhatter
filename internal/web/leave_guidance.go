package web

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/dates"
)

// errGuidanceRangeOutOfBounds is returned when the requested range
// falls outside the window the guidance may walk.
//
// The range arrives in a query string on a GET, so it is untrusted
// input: /leave/impact?start_date=0001-01-01&end_date=9999-12-31 is
// two and a half million business days, and the walk rebuilds the
// team's presence for every one of them. The error is an ordinary
// error, not a crash: the caller shows nothing and carries on.
var errGuidanceRangeOutOfBounds = errors.New("the requested date range is outside the planning window")

// guidanceDaysCapacity is how many days the guidance slice is sized
// for: a request covers a fortnight of working days at most, and the
// slice grows anyway.
const guidanceDaysCapacity = 16

// guidanceHistoryMonths is how far back the guidance may reach.
//
// The bound is a performance guard, not a business rule: the walk
// covers the range day by day, so a start date in the distant past
// turns one request into thousands of state rebuilds. A proposal
// itself is bounded much more tightly (see leaveBackdateMonths), so
// this bound only ever catches a hand-crafted range.
const guidanceHistoryMonths = 60

// The verdicts a day can carry. The guidance never blocks a decision —
// it tells the admin what approving a proposal would do to the day.
const (
	// GuidanceVerdictOK means the day stays at or above the on-site
	// floor, even with every pending proposal applied.
	GuidanceVerdictOK = "ok"

	// GuidanceVerdictWarn means this proposal on its own keeps the day
	// at or above the floor, but the other pending proposals would
	// push it under.
	GuidanceVerdictWarn = "warn"

	// GuidanceVerdictBelowFloor means this proposal on its own would
	// push the day under the on-site floor.
	GuidanceVerdictBelowFloor = "below-floor"
)

// DayGuidance is the guidance for a single day of a proposal's range.
type DayGuidance struct {
	// Date is the day, formatted as "2006-01-02".
	Date string
	// OnSite is how many people are on site that day, counting
	// approved leave and approved WFH only.
	OnSite int
	// OnSiteAfter is the on-site count if the proposal under
	// evaluation were approved.
	OnSiteAfter int
	// PendingOthers is how many OTHER members have a pending proposal
	// covering this day and are currently on site.
	PendingOthers int
	// Floor is the minimum on-site count the team keeps.
	Floor int
	// Verdict is one of the GuidanceVerdict constants.
	Verdict string
}

// GuidanceInput describes the proposal the guidance is computed for.
type GuidanceInput struct {
	// MemberID is the member the proposal belongs to.
	MemberID string
	// StartDate and EndDate bound the range, formatted as
	// "2006-01-02".
	StartDate string
	EndDate   string
}

// buildGuidance computes the per-day on-site guidance for a proposed
// leave range. It returns one entry per business day — weekends and
// public holidays are skipped, because nobody is on site then.
//
// The on-site count is approved reality: active members, minus the
// permanently-remote ones, minus the ones on approved leave, minus the
// ones on approved WFH. Pending proposals do not change the count;
// they are reported separately so the admin can see that the day is
// contested.
func (h *Handler) buildGuidance(ctx context.Context, in GuidanceInput) ([]DayGuidance, error) {
	start, end, err := parseGuidanceRange(in.StartDate, in.EndDate)
	if err != nil {
		return nil, err
	}

	// The range is clamped before anything is loaded or walked. The
	// walk is a per-day rebuild of the team's presence, so an
	// unbounded range is a denial of service on the server.
	if boundsErr := h.guidanceRangeWithinBounds(start, end); boundsErr != nil {
		return nil, boundsErr
	}

	g, err := h.newGuidanceContext(ctx, start, end)
	if err != nil {
		return nil, err
	}
	return h.guidanceFor(g, in.MemberID, start, end), nil
}

// guidanceContext holds the team's presence for a range of days and
// the per-day states it produced.
//
// The approval queue asks for the guidance of every pending request.
// Computing each request on its own meant reloading the presence and
// rebuilding every day for every request: a queue of ten requests
// cost ten times the work for the same days. The days are the same
// days, so they are built once and shared.
type guidanceContext struct {
	members   []database.TeamMember
	leaves    []database.LeaveRecord
	wfh       []database.WFHRequest
	proposals []database.LeaveProposal
	floor     int
	states    map[string]leaveDayStates
}

// newGuidanceContext loads the team's presence for a range of days.
func (h *Handler) newGuidanceContext(ctx context.Context, start, end time.Time) (*guidanceContext, error) {
	startStr := start.Format("2006-01-02")
	endStr := end.Format("2006-01-02")

	members, err := h.db.GetActiveTeamMembers(ctx)
	if err != nil {
		return nil, err
	}
	leaves, err := h.db.GetLeaveRecordsInRange(ctx, startStr, endStr)
	if err != nil {
		return nil, err
	}
	wfhRows, err := h.db.GetApprovedWFHRequestsInRange(ctx, startStr, endStr)
	if err != nil {
		return nil, err
	}
	proposals, err := h.db.ListLeaveProposalsInRange(ctx, database.LeaveProposalStatusProposed, startStr, endStr)
	if err != nil {
		return nil, err
	}

	return &guidanceContext{
		members:   members,
		leaves:    leaves,
		wfh:       wfhRows,
		proposals: proposals,
		floor:     h.minOnsiteCount(members),
		states:    make(map[string]leaveDayStates),
	}, nil
}

// dayStates returns the states of one day, building them the first
// time the day is asked for.
func (g *guidanceContext) dayStates(dateStr string) leaveDayStates {
	if s, ok := g.states[dateStr]; ok {
		return s
	}
	s := buildLeaveDayStates(g.members, g.leaves, g.wfh, g.proposals, dateStr)
	g.states[dateStr] = s
	return s
}

// newQueueGuidance loads the presence for the span the queue's
// requests cover.
//
// The span is the earliest start and the latest end among them: the
// requests share their days, so one load answers for all of them.
func (h *Handler) newQueueGuidance(ctx context.Context, proposals []database.LeaveProposal) (*guidanceContext, error) {
	start, end, ok := queueGuidanceRange(proposals)
	if !ok {
		return &guidanceContext{states: make(map[string]leaveDayStates)}, nil
	}
	return h.newGuidanceContext(ctx, start, end)
}

// queueGuidanceRange returns the span the queue's requests cover: the
// earliest start and the latest end among the ones that carry a
// readable date.
func queueGuidanceRange(proposals []database.LeaveProposal) (time.Time, time.Time, bool) {
	var start, end time.Time
	for i := range proposals {
		s, err := time.Parse("2006-01-02", proposals[i].StartDate)
		if err != nil {
			continue
		}
		e, err := time.Parse("2006-01-02", proposals[i].EndDate)
		if err != nil {
			continue
		}
		if start.IsZero() || s.Before(start) {
			start = s
		}
		if end.IsZero() || e.After(end) {
			end = e
		}
	}
	if start.IsZero() {
		return time.Time{}, time.Time{}, false
	}
	return start, end, true
}

// guidanceForProposal computes the guidance for one request of the
// queue.
//
// A request whose range falls outside the window the guidance may walk
// gets no guidance: the guidance is advisory, so it never blocks a
// decision, and one impossible request must not break the page.
func (h *Handler) guidanceForProposal(g *guidanceContext, p *database.LeaveProposal) []DayGuidance {
	start, end, err := parseGuidanceRange(p.StartDate, p.EndDate)
	if err != nil {
		return nil
	}
	if err := h.guidanceRangeWithinBounds(start, end); err != nil {
		return nil
	}
	return h.guidanceFor(g, p.MemberID, start, end)
}

// guidanceFor computes the guidance for one request over its range,
// against the shared day states.
//
// The request under evaluation is not one of the other pending
// requests, so the member's own pending row is subtracted from the
// count of the contested days.
func (h *Handler) guidanceFor(g *guidanceContext, evaluatedID string, start, end time.Time) []DayGuidance {
	days := make([]DayGuidance, 0, guidanceDaysCapacity)
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		if h.isNonBusinessDay(d) {
			continue
		}
		days = append(days, g.guidanceFor(d, evaluatedID, g.floor))
	}
	return days
}

// guidanceRangeWithinBounds refuses a range that falls outside the
// window the guidance may walk.
//
// The range arrives in a query string, so it is untrusted input. The
// walk rebuilds the team's presence for every business day of it, so
// /leave/impact?start_date=0001-01-01&end_date=9999-12-31 is two and
// a half million rebuilds on one request. The bounds are the ones the
// app already uses: a request may not be filed further back than the
// history window and not further ahead than the planning horizon.
//
// The error is an ordinary error, not a crash: the caller shows
// nothing and carries on.
func (h *Handler) guidanceRangeWithinBounds(start, end time.Time) error {
	now := time.Now().UTC()

	earliest := now.AddDate(0, -guidanceHistoryMonths, 0)
	latest := now.AddDate(0, h.leavePlanningHorizonMonths()+1, 0)

	if start.Before(earliest) || end.After(latest) {
		return errGuidanceRangeOutOfBounds
	}
	return nil
}

// minOnsiteCount returns the minimum on-site headcount the team keeps.
// It comes from the WFH service's own floor configuration, so the
// leave guidance and the WFH settlement always agree.
//
// The floor is computed on the ON-SITE POOL: the active members minus
// the ones who never come on site. The seat-cap picker and the
// dashboard count that pool, so counting the whole headcount here
// would demand more people in the room than the office is allowed to
// hold — a day the cap permits would be painted red as below floor.
func (h *Handler) minOnsiteCount(members []database.TeamMember) int {
	if h.wfhService == nil {
		return 1
	}
	return h.wfhService.MinOnsiteCount(onSitePoolSize(members))
}

// onSitePoolSize returns the number of members who could be in the
// office: the active team minus the ones who never come on site.
//
// One place counts the pool, so the guidance's floor and the
// dashboard's floor band cannot drift apart.
func onSitePoolSize(members []database.TeamMember) int {
	pool := 0
	for i := range members {
		if !members[i].IsPermanentWFH {
			pool++
		}
	}
	return pool
}

// isNonBusinessDay reports whether a date is a weekend or a public
// holiday. Those days carry no on-site headcount.
func (h *Handler) isNonBusinessDay(d time.Time) bool {
	if dates.IsWeekend(d) {
		return true
	}
	if h.holidayLookup == nil {
		return false
	}
	_, isHoliday := h.holidayLookup.GetHoliday(d.Format("2006-01-02"))
	return isHoliday
}

// guidanceFor computes the guidance for one day.
//
// The day states are the same ones the planning board draws, so the
// numbers the admin decides on and the numbers the team sees agree.
func (g *guidanceContext) guidanceFor(d time.Time, evaluatedID string, floor int) DayGuidance {
	dateStr := d.Format("2006-01-02")
	day := g.dayStates(dateStr)

	after := day.onSite
	if day.onSiteState(evaluatedID) {
		after--
	}

	// The request under evaluation is not one of the other pending
	// requests.
	pendingOthers := len(day.pending)
	if _, isPending := day.pending[evaluatedID]; isPending {
		pendingOthers--
	}

	verdict := GuidanceVerdictOK
	switch {
	case after < floor:
		verdict = GuidanceVerdictBelowFloor
	case after-pendingOthers < floor:
		verdict = GuidanceVerdictWarn
	}

	return DayGuidance{
		Date:          dateStr,
		OnSite:        day.onSite,
		OnSiteAfter:   after,
		PendingOthers: pendingOthers,
		Floor:         floor,
		Verdict:       verdict,
	}
}

// leaveCoversDate reports whether a leave record covers the given day.
func leaveCoversDate(leave *database.LeaveRecord, dateStr string) bool {
	start := leave.StartDate.Format("2006-01-02")
	end := leave.EndDate.Format("2006-01-02")
	return dateStr >= start && dateStr <= end
}

// parseGuidanceRange parses and validates a proposal's date range.
func parseGuidanceRange(startDate, endDate string) (time.Time, time.Time, error) {
	start, err := time.Parse("2006-01-02", startDate)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid start date %q: %w", startDate, err)
	}
	end, err := time.Parse("2006-01-02", endDate)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid end date %q: %w", endDate, err)
	}
	if end.Before(start) {
		return time.Time{}, time.Time{}, fmt.Errorf("end date %q is before start date %q", endDate, startDate)
	}
	return start, end, nil
}
