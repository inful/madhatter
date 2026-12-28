package web

import (
	"github.com/inful/madhatter/internal/database"
)

// The cell states a member can be in on a given day. A member is in
// exactly one state: approved leave wins, then a permanently-remote or
// an approved WFH day, then a pending request.
const (
	PlanningStateOnSite     = "onsite"
	PlanningStateLeave      = "leave"
	PlanningStateConference = "conference"
	PlanningStateWFH        = "wfh"
	PlanningStateProposed   = "proposed"
)

// PlanningCell is one member's state on one day.
type PlanningCell struct {
	// State is one of the PlanningState constants.
	State string
	// ProposalID is set when the cell is a pending proposal.
	ProposalID string
}

// leaveDayStates is who is where on one day.
type leaveDayStates struct {
	// states is every member's state that day, keyed by member id.
	states map[string]PlanningCell
	// onSite is how many people are actually in the office: the
	// active members, minus the permanently-remote ones, minus the
	// approved leave and approved WFH days.
	onSite int
	// pending is the members with a leave request waiting for an
	// admin. They are still in the office — a request is not an
	// absence until it is approved.
	pending map[string]struct{}
}

// buildLeaveDayStates works out who is where on a day.
//
// The planning board and the approval guidance both need this, and
// they have to agree: the admin decides on the numbers the board
// shows. Keeping it in one place is what stops them from drifting
// apart.
//
// The WFH rows it reads are the ones of THAT day: the views rebuild
// the day's presence for every working day of the horizon, and
// handing the rule every row of the year made the cost the days
// times the rows.
func buildLeaveDayStates(inputs planningInputs, dateStr string) leaveDayStates {
	members := inputs.members
	states := initialDayStates(members)
	markPermanentWFH(states, members)
	onLeave := markLeave(states, inputs.leaves, dateStr)
	markWFH(states, members, inputs.wfhByDate[dateStr], onLeave, dateStr)
	pending := markPendingProposals(states, inputs.proposals, dateStr)

	return leaveDayStates{
		states:  states,
		onSite:  countOnSite(states),
		pending: pending,
	}
}

// initialDayStates puts every member in the office.
func initialDayStates(members []database.TeamMember) map[string]PlanningCell {
	states := make(map[string]PlanningCell, len(members))
	for i := range members {
		states[members[i].ID] = PlanningCell{State: PlanningStateOnSite}
	}
	return states
}

// markPermanentWFH marks the members who never come on site.
func markPermanentWFH(states map[string]PlanningCell, members []database.TeamMember) {
	for i := range members {
		if !members[i].IsPermanentWFH {
			continue
		}
		states[members[i].ID] = PlanningCell{State: PlanningStateWFH}
	}
}

// markLeave marks the members who are away on approved leave.
//
// Two overlapping rows for the same person are one absence, not two:
// the second row does not change the state.
//
// It returns the members the leave rows cover that day: the rule for
// who is at home needs them.
func markLeave(states map[string]PlanningCell, leaves []database.LeaveRecord, dateStr string) map[string]struct{} {
	onLeave := make(map[string]struct{}, len(leaves))
	for i := range leaves {
		l := &leaves[i]
		if !leaveCoversDate(l, dateStr) {
			continue
		}
		onLeave[l.MemberID] = struct{}{}
		current, known := states[l.MemberID]
		if !known || current.State == PlanningStateLeave || current.State == PlanningStateConference {
			continue
		}
		state := PlanningStateLeave
		if l.LeaveType == database.LeaveTypeConference {
			state = PlanningStateConference
		}
		states[l.MemberID] = PlanningCell{State: state}
	}
	return onLeave
}

// markWFH marks the members who work from home that day.
//
// Who is at home is the shared rule (database.AtHomeMemberIDs): an
// approved row, or a contractual recurring weekday — unless an
// explicit decision for that day says otherwise. The guidance used to
// count only the rows that exist, so a member whose contracted day the
// materialiser had not reached yet was counted as being in the office,
// and the day read "above floor" when it was not.
func markWFH(states map[string]PlanningCell, members []database.TeamMember, wfhRows []database.WFHRequest, onLeave map[string]struct{}, dateStr string) {
	for id := range database.AtHomeMemberIDs(members, dateStr, wfhRows, onLeave) {
		current, known := states[id]
		if !known || current.State != PlanningStateOnSite {
			continue
		}
		states[id] = PlanningCell{State: PlanningStateWFH}
	}
}

// markPendingProposals marks the members with a request waiting for
// an admin and returns the members they cover. A request is not an
// absence: the member is still in the office until it is approved.
func markPendingProposals(states map[string]PlanningCell, proposals []database.LeaveProposal, dateStr string) map[string]struct{} {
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

// onSiteState reports whether the member is in the office that day,
// counting a member with a pending request as still in the office.
func (s leaveDayStates) onSiteState(memberID string) bool {
	cell, known := s.states[memberID]
	if !known {
		return false
	}
	return cell.State == PlanningStateOnSite || cell.State == PlanningStateProposed
}
