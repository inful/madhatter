package api

import (
	"context"
	"database/sql"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/wfh"
)

// -- Input/Output types -------------------------------------------------------

type CreateWFHInput struct {
	Body struct {
		Date string `doc:"Date in YYYY-MM-DD format" json:"date" maxLength:"10" minLength:"10"`
	}
}

type WFHRequestOutput struct {
	Body database.WFHRequest `json:""`
}

type ListWFHOutput struct {
	Body struct {
		Requests []database.WFHRequest `json:"requests"`
	}
}

type WFHIDInput struct {
	ID string `minLength:"1" path:"id"`
}

type WFHMessageOutput struct {
	Body struct {
		Message string `json:"message"`
	}
}

type WFHQuotaOutput struct {
	Body wfh.QuotaStatus `json:""`
}

type WFHSettleOutput struct {
	Body struct {
		Message string `json:"message"`
	}
}

// -- Helpers ------------------------------------------------------------------

// wfhDomainToHumaError maps WFH domain errors to appropriate HUMA HTTP errors.
//
// The status code and body come from the shared database.WFHErrorFor table
// so adding a new ErrWFH* sentinel only requires an entry in that table.
//
// The context is carried so the unexpected-error branch can log the cause
// against the request that hit it.
func wfhDomainToHumaError(ctx context.Context, err error) error {
	info, ok := database.WFHErrorFor(err)
	if !ok {
		return internalError(ctx, "An unexpected error occurred", err)
	}
	return huma.NewError(info.Status, info.Message)
}

// resolveMemberID resolves the team member ID for the logged-in user;
// returns the empty string when the user is not a team member.
//
// One copy for the whole API: the swaps and the calendar used to have
// their own, and theirs answered 403 for every error from the lookup
// — swallowed, never logged — so a dead database was reported to the
// caller as "you are not registered as a team member".
func (s *Server) resolveMemberID(ctx context.Context) (string, error) {
	user, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return "", huma.Error401Unauthorized("Authentication required")
	}

	member, err := s.db.GetMemberByEmail(ctx, user.Email)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", huma.Error403Forbidden("You are not registered as a team member")
		}

		return "", internalError(ctx, "Failed to look up team member", err)
	}
	if member == nil {
		return "", huma.Error403Forbidden("You are not registered as a team member")
	}

	return member.ID, nil
}

// -- Handlers -----------------------------------------------------------------

// handleReportWFHToday is the API entry point for the same-day
// "unforeseen WFH" path. The handler resolves the session's member,
// calls Service.ReportToday (which creates the row + settles it
// inline), and returns the request with its final status.
//
// Status codes:
//   - 201 Created   — request was persisted and settled (status
//     reflects the outcome: approved or denied)
//   - 409 Conflict  — duplicate (any existing row for today)
//   - 422 — quota exhausted / invalid date / holiday
//   - 503 — WFH feature disabled
//
// The handler does NOT treat "denied by capacity floor" as an error —
// the row is created with status=denied so the user sees the
// outcome in the response body. They retried by choice; this is the
// system enforcing fairness, not a client mistake.
func (s *Server) handleReportWFHToday(ctx context.Context, _ *struct{}) (*WFHRequestOutput, error) {
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	memberID, err := s.resolveMemberID(ctx)
	if err != nil {
		return nil, err
	}

	if s.wfhService == nil || !s.wfhService.IsEnabled() {
		return nil, wfhDomainToHumaError(ctx, database.ErrWFHDisabled)
	}

	req, err := s.wfhService.ReportToday(ctx, memberID)
	if err != nil {
		return nil, wfhDomainToHumaError(ctx, err)
	}

	return &WFHRequestOutput{Body: req}, nil
}

// handleRequestWFH creates a new pending WFH request for the authenticated user.
//
// The WFH feature switch comes first: with WFH_ENABLED=false the
// service is not built at all, so the horizon and the quota cannot be
// enforced. Writing the row anyway would produce a pending request
// the settlement never looks at — and one that skipped every rule the
// feature exists to enforce.
//
//nolint:cyclop // The feature switch, the horizon, the quota and the persistence checks are sequential and explicit.
func (s *Server) handleRequestWFH(ctx context.Context, input *CreateWFHInput) (*WFHRequestOutput, error) {
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	if s.wfhService == nil || !s.wfhService.IsEnabled() {
		return nil, wfhDomainToHumaError(ctx, database.ErrWFHDisabled)
	}

	memberID, err := s.resolveMemberID(ctx)
	if err != nil {
		return nil, err
	}

	// Enforce request horizon before anything else.
	if horizonErr := s.wfhService.ValidateRequestDate(input.Body.Date); horizonErr != nil {
		return nil, wfhDomainToHumaError(ctx, horizonErr)
	}

	// Enforce quota before creating the request.
	hasQuota, quotaErr := s.wfhService.CheckQuota(ctx, memberID, input.Body.Date)
	if quotaErr != nil {
		// Every sentinel the shared table knows is a client error: the
		// table carries the status and the wording. The old check
		// named two of them by hand, and the weekend one — which the
		// quota check returns for a Saturday — fell through to the
		// branch below and answered 500.
		if _, known := database.WFHErrorFor(quotaErr); known {
			return nil, wfhDomainToHumaError(ctx, quotaErr)
		}

		return nil, internalError(ctx, "Failed to check WFH quota", quotaErr)
	}
	if !hasQuota {
		return nil, huma.Error422UnprocessableEntity("WFH quota for this period has been reached", nil)
	}

	req, err := s.db.CreateWFHRequest(ctx, memberID, input.Body.Date)
	if err != nil {
		return nil, wfhDomainToHumaError(ctx, err)
	}

	return &WFHRequestOutput{Body: *req}, nil
}

// handleListWFH lists WFH requests. Regular users see their own; admins see all.
func (s *Server) handleListWFH(ctx context.Context, _ *struct{}) (*ListWFHOutput, error) {
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	user, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	var requests []database.WFHRequest
	var err error

	if auth.IsAdminSession(user) {
		requests, err = s.db.GetAllWFHRequests(ctx)
	} else {
		memberID, resolveErr := s.resolveMemberID(ctx)
		if resolveErr != nil {
			return nil, resolveErr
		}
		requests, err = s.db.GetWFHRequestsByMember(ctx, memberID)
	}
	if err != nil {
		return nil, internalError(ctx, "Failed to retrieve WFH requests", err)
	}

	// Enrich with member names.
	members, _ := s.db.GetActiveTeamMembers(ctx)
	memberMap := mapMembersByID(members)
	for i := range requests {
		if m, ok := memberMap[requests[i].MemberID]; ok {
			requests[i].MemberName = m.Name
		}
	}

	resp := &ListWFHOutput{}
	resp.Body.Requests = requests
	return resp, nil
}

// handleCancelWFH lets the authenticated user cancel their own pending WFH request.
func (s *Server) handleCancelWFH(ctx context.Context, input *WFHIDInput) (*WFHMessageOutput, error) {
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	memberID, err := s.resolveMemberID(ctx)
	if err != nil {
		return nil, err
	}

	if err := s.db.CancelWFHRequest(ctx, input.ID, memberID); err != nil {
		return nil, wfhDomainToHumaError(ctx, err)
	}

	resp := &WFHMessageOutput{}
	resp.Body.Message = "WFH request cancelled"
	return resp, nil
}

// handleWithdrawWFH lets an admin withdraw an approved WFH
// request. Allowed as long as the WFH date has not yet passed.
func (s *Server) handleWithdrawWFH(ctx context.Context, input *WFHIDInput) (*WFHMessageOutput, error) {
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	user, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}
	if !auth.IsAdminSession(user) {
		return nil, huma.Error403Forbidden("Admin access required")
	}

	if err := s.db.WithdrawWFHRequest(ctx, input.ID, user.UserID); err != nil {
		return nil, wfhDomainToHumaError(ctx, err)
	}

	resp := &WFHMessageOutput{}
	resp.Body.Message = "WFH request withdrawn"
	return resp, nil
}

// handleSettleWFH triggers a manual settlement run (admin only).
func (s *Server) handleSettleWFH(ctx context.Context, _ *struct{}) (*WFHSettleOutput, error) {
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	user, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	// The published spec says sessionAuth for this endpoint and
	// nothing else, so the server has to agree: a bearer token that
	// leaked must not be able to settle the queue. The three token
	// endpoints enforce the same rule.
	if err := requireSessionAuth(ctx); err != nil {
		return nil, err
	}

	if !auth.IsAdminSession(user) {
		return nil, huma.Error403Forbidden("Admin access required")
	}

	if s.wfhService == nil {
		return nil, huma.Error503ServiceUnavailable("WFH service is not enabled")
	}

	if err := s.wfhService.SettlePendingRequests(ctx); err != nil {
		return nil, internalError(ctx, "Settlement failed", err)
	}

	resp := &WFHSettleOutput{}
	resp.Body.Message = "WFH settlement completed"
	return resp, nil
}

// handleWFHQuota returns the current user's WFH quota status for the active period.
func (s *Server) handleWFHQuota(ctx context.Context, _ *struct{}) (*WFHQuotaOutput, error) {
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	memberID, err := s.resolveMemberID(ctx)
	if err != nil {
		return nil, err
	}

	if s.wfhService == nil {
		return nil, huma.Error503ServiceUnavailable("WFH service is not enabled")
	}

	quota, err := s.wfhService.GetQuotaStatus(ctx, memberID)
	if err != nil {
		return nil, internalError(ctx, "Failed to get quota status", err)
	}

	return &WFHQuotaOutput{Body: quota}, nil
}

// handleGetWFHByDate returns WFH requests for a specific date (admin only).
func (s *Server) handleGetWFHByDate(ctx context.Context, input *struct {
	Date string `maxLength:"10" minLength:"10" path:"date"`
},
) (*ListWFHOutput, error) {
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}

	user, ok := auth.GetUserFromContext(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}
	if !auth.IsAdminSession(user) {
		return nil, huma.Error403Forbidden("Admin access required")
	}

	requests, err := s.db.GetWFHRequestsByDate(ctx, input.Date)
	if err != nil {
		return nil, wfhDomainToHumaError(ctx, err)
	}

	members, _ := s.db.GetActiveTeamMembers(ctx)
	memberMap := mapMembersByID(members)
	for i := range requests {
		if m, ok2 := memberMap[requests[i].MemberID]; ok2 {
			requests[i].MemberName = m.Name
		}
	}

	resp := &ListWFHOutput{}
	resp.Body.Requests = requests
	return resp, nil
}
