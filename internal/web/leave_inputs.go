package web

import (
	"context"
	"time"

	"github.com/inful/madhatter/internal/database"
)

// planningInputs is everything the leave views are built from: the
// team, the approved leave, the approved WFH days and the requests
// waiting for a decision.
type planningInputs struct {
	members   []database.TeamMember
	leaves    []database.LeaveRecord
	wfh       []database.WFHRequest
	proposals []database.LeaveProposal
}

// loadPlanningInputs reads everything the leave views need for a range.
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

// proposalCoversDate reports whether a proposal covers the given day.
func proposalCoversDate(p *database.LeaveProposal, dateStr string) bool {
	return dateStr >= p.StartDate && dateStr <= p.EndDate
}
