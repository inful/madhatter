package api

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
)

// The statuses a leave request can be in. The list reads them one
// after the other: the database has no query for "one member's
// requests".
var leaveProposalStatuses = []string{
	database.LeaveProposalStatusProposed,
	database.LeaveProposalStatusApproved,
	database.LeaveProposalStatusDenied,
	database.LeaveProposalStatusCancelled,
}

type ListLeaveProposalsOutput struct {
	Body struct {
		Proposals []database.LeaveProposal `json:"proposals"`
	}
}

type CancelLeaveProposalInput struct {
	ID string `minLength:"1" path:"id"`
}

type CancelLeaveProposalOutput struct {
	Body struct {
		Message string `json:"message"`
	}
}

// handleListLeaveProposals lists the caller's own leave requests.
//
// The API could file a request but never see it: the requests page
// showed the team and the API showed nothing, so a script that filed
// a request never saw it again.
func (s *Server) handleListLeaveProposals(ctx context.Context, _ *struct{}) (*ListLeaveProposalsOutput, error) {
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	memberID, err := s.resolveMemberID(ctx)
	if err != nil {
		return nil, err
	}

	proposals, err := s.memberLeaveProposals(ctx, memberID)
	if err != nil {
		return nil, internalError(ctx, "Failed to list leave requests", err)
	}

	resp := &ListLeaveProposalsOutput{}
	resp.Body.Proposals = proposals
	return resp, nil
}

// memberLeaveProposals returns the member's own requests, oldest
// first.
func (s *Server) memberLeaveProposals(ctx context.Context, memberID string) ([]database.LeaveProposal, error) {
	out := make([]database.LeaveProposal, 0)
	for _, status := range leaveProposalStatuses {
		rows, err := s.db.ListLeaveProposalsByStatus(ctx, status)
		if err != nil {
			return nil, err
		}
		for i := range rows {
			if rows[i].MemberID == memberID {
				out = append(out, rows[i])
			}
		}
	}

	slices.SortFunc(out, func(a, b database.LeaveProposal) int {
		return strings.Compare(a.StartDate, b.StartDate)
	})

	return out, nil
}

// handleCancelLeaveProposal withdraws a leave request.
//
// The proposer may cancel their own; an admin may cancel anybody's.
// The web has the same path and the API had none: a member who
// changed their mind could only wait for an admin to deny the
// request.
func (s *Server) handleCancelLeaveProposal(ctx context.Context, input *CancelLeaveProposalInput) (*CancelLeaveProposalOutput, error) {
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	user, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	proposal, err := s.fetchLeaveProposal(ctx, input.ID)
	if err != nil {
		return nil, err
	}

	// The check is on the row, not on the path: a request that is not
	// the caller's is refused however it was addressed.
	if err := s.checkLeaveProposalOwner(ctx, user, proposal); err != nil {
		return nil, err
	}

	if proposal.Status != database.LeaveProposalStatusProposed {
		return nil, huma.Error409Conflict("This leave request was already decided")
	}

	if err := s.cancelLeaveProposal(ctx, input.ID, user.UserID); err != nil {
		return nil, err
	}

	resp := &CancelLeaveProposalOutput{}
	resp.Body.Message = "Leave request cancelled"
	return resp, nil
}

// fetchLeaveProposal loads a request and tells a request that is not
// there from a broken database.
func (s *Server) fetchLeaveProposal(ctx context.Context, id string) (*database.LeaveProposal, error) {
	proposal, err := s.db.GetLeaveProposal(ctx, id)
	if err != nil {
		if errors.Is(err, database.ErrLeaveProposalNotFound) {
			return nil, huma.Error404NotFound("Leave request not found")
		}

		return nil, internalError(ctx, "Failed to fetch the leave request", err)
	}

	return proposal, nil
}

// checkLeaveProposalOwner refuses a request that is not the caller's.
// An admin may cancel anybody's.
func (s *Server) checkLeaveProposalOwner(ctx context.Context, user *sqlc.GetSessionByTokenRow, proposal *database.LeaveProposal) error {
	if auth.IsAdminSession(user) {
		return nil
	}

	self, err := s.resolveMemberID(ctx)
	if err != nil {
		return err
	}
	if proposal.MemberID != self {
		return huma.Error403Forbidden("You can only cancel your own leave requests")
	}

	return nil
}

// cancelLeaveProposal withdraws the request.
func (s *Server) cancelLeaveProposal(ctx context.Context, id, decidedBy string) error {
	if err := s.db.TransitionLeaveProposal(ctx, id,
		database.LeaveProposalStatusProposed,
		database.LeaveProposalStatusCancelled,
		decidedBy, ""); err != nil {
		if errors.Is(err, database.ErrLeaveProposalStateConflict) {
			return huma.Error409Conflict("This leave request was already decided")
		}

		return internalError(ctx, "Failed to cancel the leave request", err)
	}

	return nil
}
