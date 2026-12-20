package web

import (
	"context"
	"fmt"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/dates"
)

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

	members, err := h.db.GetActiveTeamMembers(ctx)
	if err != nil {
		return nil, err
	}
	leaves, err := h.db.GetLeaveRecordsInRange(ctx, in.StartDate, in.EndDate)
	if err != nil {
		return nil, err
	}
	wfhRows, err := h.db.GetApprovedWFHRequestsInRange(ctx, in.StartDate, in.EndDate)
	if err != nil {
		return nil, err
	}
	proposals, err := h.db.ListLeaveProposalsInRange(ctx, database.LeaveProposalStatusProposed, in.StartDate, in.EndDate)
	if err != nil {
		return nil, err
	}

	floor := h.minOnsiteCount(len(members))
	day := guidanceDayData{
		members:     members,
		leaves:      leaves,
		wfh:         wfhRows,
		proposals:   proposals,
		evaluatedID: in.MemberID,
	}

	days := make([]DayGuidance, 0, len(members))
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		if h.isNonBusinessDay(d) {
			continue
		}
		days = append(days, day.guidanceFor(d, floor))
	}
	return days, nil
}

// minOnsiteCount returns the minimum on-site headcount the team keeps.
// It comes from the WFH service's own floor configuration, so the
// leave guidance and the WFH settlement always agree.
func (h *Handler) minOnsiteCount(totalActive int) int {
	if h.wfhService == nil {
		return 1
	}
	return h.wfhService.MinOnsiteCount(totalActive)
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

// guidanceDayData holds the loaded state the per-day guidance is
// computed from.
type guidanceDayData struct {
	members     []database.TeamMember
	leaves      []database.LeaveRecord
	wfh         []database.WFHRequest
	proposals   []database.LeaveProposal
	evaluatedID string
}

// guidanceFor computes the guidance for one day.
//
// The day states are the same ones the planning board draws, so the
// numbers the admin decides on and the numbers the team sees agree.
func (g guidanceDayData) guidanceFor(d time.Time, floor int) DayGuidance {
	dateStr := d.Format("2006-01-02")
	day := buildLeaveDayStates(g.members, g.leaves, g.wfh, g.proposals, dateStr)

	after := day.onSite
	if day.onSiteState(g.evaluatedID) {
		after--
	}

	// The request under evaluation is not one of the other pending
	// requests.
	pendingOthers := len(day.pending)
	if _, isPending := day.pending[g.evaluatedID]; isPending {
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
