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

	// wfhByDate indexes the WFH rows by the day they fall on.
	//
	// The rule for who is at home reads the rows of ONE day, and it
	// used to be handed every row of the range and pick the day's out
	// of them: the leave views rebuild the day's presence for every
	// working day of the twelve-month horizon, so the cost was the
	// days times the rows of the whole year. The dashboard already
	// indexes its rows this way.
	wfhByDate map[string][]database.WFHRequest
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
	// Every WFH row in the range, not only the approved ones: the rule
	// for who is at home needs to see the rows that are NOT approved,
	// because an explicit decision (a withdrawal, a denial) is what
	// tells it that a member is coming in. The bars drawn on the board
	// take the approved rows only.
	wfhRows, err := h.db.GetWFHRequestsByDateRange(ctx, rangeStart, rangeEnd)
	if err != nil {
		return planningInputs{}, err
	}
	proposals, err := h.db.ListLeaveProposalsInRange(ctx, database.LeaveProposalStatusProposed, rangeStart, rangeEnd)
	if err != nil {
		return planningInputs{}, err
	}

	wfhByDate := make(map[string][]database.WFHRequest)
	for i := range wfhRows {
		wfhByDate[wfhRows[i].Date] = append(wfhByDate[wfhRows[i].Date], wfhRows[i])
	}

	return planningInputs{
		members:   members,
		leaves:    leaves,
		wfh:       wfhRows,
		proposals: proposals,
		wfhByDate: wfhByDate,
	}, nil
}

// proposalCoversDate reports whether a proposal covers the given day.
func proposalCoversDate(p *database.LeaveProposal, dateStr string) bool {
	return dateStr >= p.StartDate && dateStr <= p.EndDate
}
