package web

import (
	"context"
	"fmt"
	"time"

	"github.com/inful/madhatter/internal/database"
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
	// ExcludeProposalID is the proposal under evaluation. It is left
	// out of PendingOthers so the proposal does not count itself.
	ExcludeProposalID string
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
		members:        members,
		leaves:         leaves,
		wfh:            wfhRows,
		proposals:      proposals,
		evaluatedID:    in.MemberID,
		excludePropoID: in.ExcludeProposalID,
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
	if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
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
	members        []database.TeamMember
	leaves         []database.LeaveRecord
	wfh            []database.WFHRequest
	proposals      []database.LeaveProposal
	evaluatedID    string
	excludePropoID string
}

// guidanceFor computes the guidance for one day.
func (g guidanceDayData) guidanceFor(d time.Time, floor int) DayGuidance {
	dateStr := d.Format("2006-01-02")

	absent := g.absentMembers(dateStr)
	onSite := 0
	evaluatedOnSite := false
	for i := range g.members {
		m := &g.members[i]
		if _, isAbsent := absent[m.ID]; isAbsent {
			continue
		}
		onSite++
		if m.ID == g.evaluatedID {
			evaluatedOnSite = true
		}
	}

	after := onSite
	if evaluatedOnSite {
		after--
	}

	pendingOthers := g.pendingAbsentMembers(dateStr, absent)

	verdict := GuidanceVerdictOK
	switch {
	case after < floor:
		verdict = GuidanceVerdictBelowFloor
	case after-pendingOthers < floor:
		verdict = GuidanceVerdictWarn
	}

	return DayGuidance{
		Date:          dateStr,
		OnSite:        onSite,
		OnSiteAfter:   after,
		PendingOthers: pendingOthers,
		Floor:         floor,
		Verdict:       verdict,
	}
}

// absentMembers returns the members who are not on site on the given
// day: the permanently-remote ones, the ones on approved leave, and
// the ones on approved WFH.
func (g guidanceDayData) absentMembers(dateStr string) map[string]struct{} {
	absent := make(map[string]struct{}, len(g.members))
	for i := range g.members {
		if g.members[i].IsPermanentWFH {
			absent[g.members[i].ID] = struct{}{}
		}
	}
	for i := range g.leaves {
		if !leaveCoversDate(&g.leaves[i], dateStr) {
			continue
		}
		absent[g.leaves[i].MemberID] = struct{}{}
	}
	for i := range g.wfh {
		if g.wfh[i].Date != dateStr {
			continue
		}
		absent[g.wfh[i].MemberID] = struct{}{}
	}
	return absent
}

// pendingAbsentMembers counts the members who are currently on site
// and have a pending proposal covering the day. The proposal under
// evaluation is left out, and a member who is already absent is not
// counted twice.
func (g guidanceDayData) pendingAbsentMembers(dateStr string, absent map[string]struct{}) int {
	seen := make(map[string]struct{}, len(g.proposals))
	for i := range g.proposals {
		p := &g.proposals[i]
		if p.ID == g.excludePropoID {
			continue
		}
		if p.MemberID == g.evaluatedID {
			continue
		}
		if !leaveCoversDate(&database.LeaveRecord{StartDate: dateToTime(p.StartDate), EndDate: dateToTime(p.EndDate)}, dateStr) {
			continue
		}
		if _, isAbsent := absent[p.MemberID]; isAbsent {
			continue
		}
		seen[p.MemberID] = struct{}{}
	}
	return len(seen)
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

// dateToTime parses a "2006-01-02" string into a time.Time at midnight
// UTC.
func dateToTime(dateStr string) time.Time {
	t, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		return time.Time{}
	}
	return t
}
