package web

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
)

// The cell states a member can be in on a given day. A member is in
// exactly one state per day: leave wins over WFH, and WFH wins over
// a pending proposal.
const (
	PlanningStateOnSite     = "onsite"
	PlanningStateLeave      = "leave"
	PlanningStateConference = "conference"
	PlanningStateWFH        = "wfh"
	PlanningStateProposed   = "proposed"
)

// daysInMonthCap is the capacity hint for a month's day list.
const daysInMonthCap = 31

// PlanningCell is one member's state on one day.
type PlanningCell struct {
	// State is one of the PlanningState constants.
	State string
	// ProposalID is set when the cell is a pending proposal.
	ProposalID string
}

// PlanningDay is one column of the board: the day itself and what the
// day looks like for the team as a whole.
type PlanningDay struct {
	// Date is the day, formatted as "2006-01-02".
	Date string
	// Weekday is the short weekday name ("Mon").
	Weekday string
	// DayNumber is the day of the month.
	DayNumber string
	// IsHoliday marks a public holiday.
	IsHoliday bool
	// HolidayName is the holiday's name, when there is one.
	HolidayName string
	// OnSite is how many people are on site that day, counting
	// approved leave and approved WFH only.
	OnSite int
	// PendingCount is how many members have a pending proposal
	// covering the day.
	PendingCount int
	// BelowFloor is true when the pending proposals would take the
	// day under the on-site floor.
	BelowFloor bool
}

// PlanningRow is one member's lane across the board.
type PlanningRow struct {
	MemberID   string
	MemberName string
	// Cells holds one entry per day, in the same order as the
	// month days.
	Cells []PlanningCell
}

// PlanningMonth is the board for one month.
type PlanningMonth struct {
	// Month is the month, formatted as "2006-01".
	Month string
	// Floor is the minimum on-site headcount the team keeps.
	Floor int
	// TotalActive is the number of active team members.
	TotalActive int
	// Days holds the columns, in date order.
	Days []PlanningDay
	// Rows holds the member lanes.
	Rows []PlanningRow
}

// planningInputs is everything the board is built from.
type planningInputs struct {
	members   []database.TeamMember
	leaves    []database.LeaveRecord
	wfh       []database.WFHRequest
	proposals []database.LeaveProposal
}

// handleLeavePlanning renders the shared leave planning board. Every
// member sees it: it is how the team coordinates who is away.
func (h *Handler) handleLeavePlanning(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if _, ok := auth.GetUserFromContext(ctx); !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	month, err := h.buildPlanningMonth(ctx, r.URL.Query().Get("month"))
	if err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return
	}

	data := map[string]any{
		"Template":     "leave_planning",
		"Month":        month,
		"PrevMonth":    h.planningMonthHref(month.Month, -1),
		"NextMonth":    h.planningMonthHref(month.Month, 1),
		"CurrentMonth": h.planningMonthHref(planningMonthLabel(), 0),
	}
	if err := h.tmpl.ExecuteTemplate(w, "leave_planning.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// buildPlanningMonth assembles the board for one month.
//
// The month is bounded by the planning horizon: the current month and
// the months up to LEAVE_PLANNING_MONTHS ahead are navigable, and
// nothing before the current month is.
//
// The board counts approved reality. A pending proposal is drawn as a
// proposal, never as an absence — but a day where the pending
// proposals would take the team under the on-site floor is flagged.
func (h *Handler) buildPlanningMonth(ctx context.Context, month string) (*PlanningMonth, error) {
	label, start, end, err := h.resolvePlanningMonth(month)
	if err != nil {
		return nil, err
	}

	inputs, err := h.loadPlanningInputs(ctx, start, end)
	if err != nil {
		return nil, err
	}

	floor := h.minOnsiteCount(len(inputs.members))
	board := &PlanningMonth{
		Month:       label,
		Floor:       floor,
		TotalActive: len(inputs.members),
	}

	dayStarts := h.planningDayStarts(start, end)
	states := make([]map[string]PlanningCell, len(dayStarts))
	for i, d := range dayStarts {
		day, memberStates := h.planningDay(d, inputs, floor)
		board.Days = append(board.Days, day)
		states[i] = memberStates
	}

	for i := range inputs.members {
		m := &inputs.members[i]
		row := PlanningRow{MemberID: m.ID, MemberName: m.Name}
		for _, memberStates := range states {
			row.Cells = append(row.Cells, memberStates[m.ID])
		}
		board.Rows = append(board.Rows, row)
	}

	return board, nil
}

// resolvePlanningMonth parses the requested month and returns the
// label plus the first and last day of the month.
func (h *Handler) resolvePlanningMonth(month string) (string, time.Time, time.Time, error) {
	label := month
	if label == "" {
		label = planningMonthLabel()
	}

	start, err := time.Parse("2006-01", label)
	if err != nil {
		return "", time.Time{}, time.Time{}, fmt.Errorf("invalid month %q: %w", month, err)
	}
	if err := h.checkPlanningMonthInHorizon(start); err != nil {
		return "", time.Time{}, time.Time{}, err
	}
	return label, start, start.AddDate(0, 1, -1), nil
}

// loadPlanningInputs reads everything the board needs for the month.
func (h *Handler) loadPlanningInputs(ctx context.Context, start, end time.Time) (planningInputs, error) {
	rangeStart := start.Format("2006-01-02")
	rangeEnd := end.Format("2006-01-02")

	members, err := h.db.GetActiveTeamMembers(ctx)
	if err != nil {
		return planningInputs{}, err
	}
	leaves, err := h.db.GetLeaveRecordsInRange(ctx, rangeStart, rangeEnd)
	if err != nil {
		return planningInputs{}, err
	}
	wfhRows, err := h.db.GetApprovedWFHRequestsInRange(ctx, rangeStart, rangeEnd)
	if err != nil {
		return planningInputs{}, err
	}
	proposals, err := h.db.ListLeaveProposalsInRange(ctx, database.LeaveProposalStatusProposed, rangeStart, rangeEnd)
	if err != nil {
		return planningInputs{}, err
	}

	return planningInputs{members: members, leaves: leaves, wfh: wfhRows, proposals: proposals}, nil
}

// planningDayStarts returns the business days the board shows. The
// current month starts today: past days have no leave rows left
// (they are purged), so showing them would claim everyone was on
// site.
func (h *Handler) planningDayStarts(start, end time.Time) []time.Time {
	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	days := make([]time.Time, 0, daysInMonthCap)
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		if h.isNonBusinessDay(d) {
			continue
		}
		if d.Before(today) && d.Year() == today.Year() && d.Month() == today.Month() {
			continue
		}
		days = append(days, d)
	}
	return days
}

// planningDay builds one column of the board and the per-member
// states that go with it.
func (h *Handler) planningDay(d time.Time, inputs planningInputs, floor int) (PlanningDay, map[string]PlanningCell) {
	dateStr := d.Format("2006-01-02")

	holidayName, isHoliday := "", false
	if h.holidayLookup != nil {
		holidayName, isHoliday = h.holidayLookup.GetHoliday(dateStr)
	}

	day := PlanningDay{
		Date:        dateStr,
		Weekday:     d.Format("Mon"),
		DayNumber:   d.Format("2"),
		IsHoliday:   isHoliday,
		HolidayName: holidayName,
	}

	states := make(map[string]PlanningCell, len(inputs.members))
	for i := range inputs.members {
		states[inputs.members[i].ID] = PlanningCell{State: PlanningStateOnSite}
	}

	// A permanently-remote member is never in the office.
	applyPermanentWFHStates(states, inputs.members)
	applyLeaveStates(states, inputs.leaves, dateStr)
	applyWFHStates(states, inputs.wfh, dateStr)
	day.PendingCount = len(applyProposalStates(states, inputs.proposals, dateStr))

	// The on-site count is the physical one — the same count the
	// approval guidance shows: a pending request is not an absence.
	day.OnSite = countOnSite(states)
	day.BelowFloor = day.OnSite-day.PendingCount < floor

	return day, states
}

// countOnSite counts the members who are in the office that day. A
// pending request does not change it.
func countOnSite(states map[string]PlanningCell) int {
	onSite := 0
	for _, cell := range states {
		if cell.State == PlanningStateOnSite || cell.State == PlanningStateProposed {
			onSite++
		}
	}
	return onSite
}

// applyPermanentWFHStates marks the members who never come on site.
func applyPermanentWFHStates(states map[string]PlanningCell, members []database.TeamMember) {
	for i := range members {
		if !members[i].IsPermanentWFH {
			continue
		}
		if _, known := states[members[i].ID]; !known {
			continue
		}
		states[members[i].ID] = PlanningCell{State: PlanningStateWFH}
	}
}

// applyLeaveStates marks the members who are away on approved leave.
//
// A member with two overlapping leave rows is one absence, not two:
// the second row does not change the state or the count.
func applyLeaveStates(states map[string]PlanningCell, leaves []database.LeaveRecord, dateStr string) {
	for i := range leaves {
		l := &leaves[i]
		if !leaveCoversDate(l, dateStr) {
			continue
		}
		current, known := states[l.MemberID]
		if !known {
			continue
		}
		if current.State == PlanningStateLeave || current.State == PlanningStateConference {
			continue
		}
		state := PlanningStateLeave
		if l.LeaveType == database.LeaveTypeConference {
			state = PlanningStateConference
		}
		states[l.MemberID] = PlanningCell{State: state}
	}
}

// applyWFHStates marks the members who work from home that day.
func applyWFHStates(states map[string]PlanningCell, wfhRows []database.WFHRequest, dateStr string) {
	for i := range wfhRows {
		w := &wfhRows[i]
		if w.Date != dateStr {
			continue
		}
		current, known := states[w.MemberID]
		if !known || current.State != PlanningStateOnSite {
			continue
		}
		states[w.MemberID] = PlanningCell{State: PlanningStateWFH}
	}
}

// applyProposalStates marks the members with a pending proposal and
// returns the members they cover.
func applyProposalStates(states map[string]PlanningCell, proposals []database.LeaveProposal, dateStr string) map[string]struct{} {
	pending := make(map[string]struct{})
	for i := range proposals {
		p := &proposals[i]
		if !proposalCoversDate(p, dateStr) {
			continue
		}
		current, known := states[p.MemberID]
		if !known || current.State != PlanningStateOnSite {
			continue
		}
		states[p.MemberID] = PlanningCell{State: PlanningStateProposed, ProposalID: p.ID}
		pending[p.MemberID] = struct{}{}
	}
	return pending
}

// proposalCoversDate reports whether a proposal covers the given day.
func proposalCoversDate(p *database.LeaveProposal, dateStr string) bool {
	return dateStr >= p.StartDate && dateStr <= p.EndDate
}

// checkPlanningMonthInHorizon rejects a month outside the navigable
// range: before the current month, or further ahead than the
// planning horizon.
func (h *Handler) checkPlanningMonthInHorizon(month time.Time) error {
	now := time.Now().UTC()
	current := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	start := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.UTC)

	if start.Before(current) {
		return fmt.Errorf("month %s is in the past", start.Format("2006-01"))
	}
	horizon := current.AddDate(0, h.leavePlanningHorizonMonths(), 0)
	if start.After(horizon) {
		return fmt.Errorf("month %s is beyond the planning horizon", start.Format("2006-01"))
	}
	return nil
}

// planningMonthLabel is the current month as "2006-01".
func planningMonthLabel() string {
	now := time.Now().UTC()
	return fmt.Sprintf("%04d-%02d", now.Year(), int(now.Month()))
}

// planningMonthHref builds the link to a month on the board.
func (h *Handler) planningMonthHref(month string, offset int) string {
	t, err := time.Parse("2006-01", month)
	if err != nil {
		return "/leave/planning"
	}
	return fmt.Sprintf("/leave/planning?month=%s", t.AddDate(0, offset, 0).Format("2006-01"))
}
