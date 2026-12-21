package api

import (
	"context"
	"errors"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/web"
)

type ReportLeaveInput struct {
	Body struct {
		MemberID  string `json:"member_id"`
		StartDate string `format:"date" json:"start_date"`
		EndDate   string `format:"date" json:"end_date"`
		LeaveType string `default:"leave" enum:"leave,conference" json:"leave_type,omitempty"`
	}
}

// normalizeLeaveType coerces empty / invalid values to plain leave so
// the API stays backwards-compatible with clients that don't send the
// new leave_type field. The DB CHECK constraint would reject invalid
// values at INSERT time, but failing at the boundary gives the client
// a clearer error than a 500 from the SQL driver.
func normalizeLeaveType(v string) string {
	if database.IsValidLeaveType(v) {
		return v
	}
	return database.LeaveTypeLeave
}

type ReportLeaveOutput struct {
	Body struct {
		// ProposalID is the id of the leave request. A reported range
		// is a request, not leave: it waits for an admin to approve it.
		ProposalID string `json:"proposal_id"`
		// Status is the proposal's status, always "proposed" on
		// creation.
		Status string `json:"status"`
		// StartDate and EndDate echo the requested range.
		StartDate string `json:"start_date"`
		EndDate   string `json:"end_date"`
		Message   string `json:"message"`
	}
}

// handleReportLeave files a leave request.
//
// A reported range is a request, not leave: it lands in the
// leave_proposals table and waits for an admin to approve it. The
// approval is what creates the leave and assigns the covers.
//
// The member id is the session's own for everyone but an admin — the
// same create-with-owner rule the web form follows. A non-admin that
// posts somebody else's member id gets their own request instead.
func (s *Server) handleReportLeave(ctx context.Context, input *ReportLeaveInput) (*ReportLeaveOutput, error) {
	// Check authentication
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	user, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	memberID := input.Body.MemberID
	if !auth.IsAdminSession(user) {
		self, err := s.resolveAPIMemberID(ctx)
		if err != nil {
			return nil, err
		}
		memberID = self
	}

	if err := validateLeaveProposalRange(input.Body.StartDate, input.Body.EndDate, auth.IsAdminSession(user)); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}

	if err := s.checkLeaveProposalOverlap(ctx, memberID, input.Body.StartDate, input.Body.EndDate); err != nil {
		return nil, err
	}

	if _, err := s.db.GetMemberByID(ctx, memberID); err != nil {
		return nil, huma.Error400BadRequest("Unknown team member")
	}

	proposalID, err := s.db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  memberID,
		StartDate: input.Body.StartDate,
		EndDate:   input.Body.EndDate,
		LeaveType: normalizeLeaveType(input.Body.LeaveType),
		Status:    database.LeaveProposalStatusProposed,
	})
	if err != nil {
		return nil, internalError(ctx, "Failed to create the leave request", err)
	}

	resp := &ReportLeaveOutput{}
	resp.Body.ProposalID = proposalID
	resp.Body.Status = database.LeaveProposalStatusProposed
	resp.Body.StartDate = input.Body.StartDate
	resp.Body.EndDate = input.Body.EndDate
	resp.Body.Message = "Leave request submitted; it waits for an admin to approve it"
	return resp, nil
}

// checkLeaveProposalOverlap refuses a request that clashes with the
// member's existing leave or with a request that is already open.
func (s *Server) checkLeaveProposalOverlap(ctx context.Context, memberID, startDate, endDate string) error {
	overlap, err := s.db.HasOverlappingLeave(ctx, memberID, startDate, endDate)
	if err != nil {
		return internalError(ctx, "Failed to check for overlapping leave", err)
	}
	if overlap {
		return huma.Error409Conflict("These dates overlap existing leave")
	}

	overlap, err = s.db.HasOverlappingLeaveProposal(ctx, memberID, startDate, endDate)
	if err != nil {
		return internalError(ctx, "Failed to check for overlapping requests", err)
	}
	if overlap {
		return huma.Error409Conflict("These dates overlap a leave request that is already open")
	}
	return nil
}

// validateLeaveProposalRange checks a requested range against the
// planning rules: the dates must be well formed and, for everyone but
// an admin, the range must start today or later and stay inside the
// planning horizon. An admin may backdate a request.
func validateLeaveProposalRange(startDate, endDate string, isAdmin bool) error {
	const dateLayout = "2006-01-02"

	start, err := time.Parse(dateLayout, startDate)
	if err != nil {
		return errors.New("start_date must be a YYYY-MM-DD date")
	}
	end, err := time.Parse(dateLayout, endDate)
	if err != nil {
		return errors.New("end_date must be a YYYY-MM-DD date")
	}
	if end.Before(start) {
		return errors.New("end_date must be on or after start_date")
	}
	now := time.Now().UTC()
	today := now.Format(dateLayout)
	// An admin may record an absence that already happened; nobody
	// else may.
	if !isAdmin && startDate < today {
		return errors.New("start_date cannot be in the past")
	}
	// The horizon applies to everyone: a request the board cannot
	// render would be invisible to the team.
	horizon := now.AddDate(0, web.LeavePlanningHorizonMonths(), 0).Format(dateLayout)
	if startDate > horizon {
		return errors.New("start_date is beyond the planning horizon")
	}
	return nil
}

type ListLeaveOutput struct {
	Body struct {
		LeaveRecords []database.LeaveRecord `json:"leave_records"`
	}
}

func (s *Server) handleListLeave(ctx context.Context, input *struct{}) (*ListLeaveOutput, error) {
	_ = input

	// Check authentication
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	// Get user from context using middleware's context key
	_, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	// Note: Returns all leave records for all team members.
	// This is intentional as the system is designed for a single team where
	// all authenticated users need visibility into leave schedules.
	// If per-user or per-team filtering is needed in the future, the query
	// would need to filter by member_id or team membership.
	leaveRecords, err := s.db.GetLeaveRecords(ctx)
	if err != nil {
		return nil, internalError(ctx, "Failed to get leave records", err)
	}

	resp := &ListLeaveOutput{}
	resp.Body.LeaveRecords = leaveRecords
	return resp, nil
}

type UpdateLeaveInput struct {
	ID   string `minLength:"1" path:"id"`
	Body struct {
		MemberID  string `json:"member_id"`
		StartDate string `format:"date" json:"start_date"`
		EndDate   string `format:"date" json:"end_date"`
		LeaveType string `default:"leave" enum:"leave,conference" json:"leave_type,omitempty"`
	}
}

type UpdateLeaveOutput struct {
	Body struct {
		Message string `json:"message"`
	}
}

func (s *Server) handleUpdateLeave(ctx context.Context, input *UpdateLeaveInput) (*UpdateLeaveOutput, error) {
	// Check authentication
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	// Get user from context using middleware's context key
	userSession, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	// Check admin privileges
	if !auth.IsAdminSession(userSession) {
		return nil, huma.Error403Forbidden("Admin privileges required")
	}

	// Preserve the existing status — it is managed by the scheduling engine.
	existing, err := s.db.GetLeaveByID(ctx, input.ID)
	if err != nil {
		// A leave that is not there is a 404, not a server fault.
		if errors.Is(err, database.ErrLeaveNotFound) {
			return nil, huma.Error404NotFound("Leave record not found")
		}
		return nil, internalError(ctx, "Failed to fetch leave record", err)
	}

	// The dates the leave has now, before the edit moves it: the
	// covers on those days go stale and must be reconciled.
	oldStartDate := existing.StartDate.Format("2006-01-02")
	oldEndDate := existing.EndDate.Format("2006-01-02")

	// The new dates must not overlap another leave of the same
	// member. The row being edited is excluded: a leave always
	// overlaps itself.
	overlap, err := s.db.HasOverlappingLeaveExcluding(ctx, input.Body.MemberID, input.Body.StartDate, input.Body.EndDate, input.ID)
	if err != nil {
		return nil, internalError(ctx, "Failed to check for overlapping leave", err)
	}
	if overlap {
		return nil, huma.Error409Conflict("These dates overlap existing leave")
	}

	if err := s.db.UpdateLeaveRecord(ctx, input.ID, input.Body.MemberID, input.Body.StartDate, input.Body.EndDate, existing.Status, normalizeLeaveType(input.Body.LeaveType)); err != nil {
		return nil, internalError(ctx, "Failed to update leave record", err)
	}

	// Update schedule after modification
	maintenance := s.newScheduleMaintenance()
	if err := maintenance.HandleLeaveEdit(ctx, input.ID, oldStartDate, oldEndDate); err != nil {
		return nil, internalError(ctx, "Failed to update schedule", err)
	}

	resp := &UpdateLeaveOutput{}
	resp.Body.Message = "Leave record updated successfully"
	return resp, nil
}

type DeleteLeaveInput struct {
	ID string `minLength:"1" path:"id"`
}

type DeleteLeaveOutput struct {
	Body struct {
		Message string `json:"message"`
	}
}

func (s *Server) handleDeleteLeave(ctx context.Context, input *DeleteLeaveInput) (*DeleteLeaveOutput, error) {
	// Check authentication
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	// Get user from context using middleware's context key
	userSession, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	// Check admin privileges
	if !auth.IsAdminSession(userSession) {
		return nil, huma.Error403Forbidden("Admin privileges required")
	}

	maintenance := s.newScheduleMaintenance()
	if err := maintenance.HandleLeaveDelete(ctx, input.ID); err != nil {
		return nil, internalError(ctx, "Failed to delete leave record", err)
	}

	resp := &DeleteLeaveOutput{}
	resp.Body.Message = "Leave record deleted successfully"
	return resp, nil
}
