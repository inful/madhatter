package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
)

// defaultLeavePlanningMonths is how far ahead leave may be proposed
// when LEAVE_PLANNING_MONTHS is not set.
const defaultLeavePlanningMonths = 12

// The reasons a proposal is refused. They are user-facing, so they
// read as sentences rather than as codes.
var (
	errLeaveProposalInPast        = errors.New("leave cannot start in the past")
	errLeaveProposalBeyondHorizon = errors.New("leave is further ahead than the planning horizon")
	errLeaveProposalOverlapLeave  = errors.New("these dates overlap existing leave")
	errLeaveProposalOverlapProps  = errors.New("these dates overlap a leave request you already made")
)

// handleLeaveProposalCreate turns a leave request into a proposal.
//
// The request is NOT leave yet: it lands in the leave_proposals table
// as 'proposed' and waits for an admin. Nothing is written to
// leave_records and no cover is assigned until the admin approves.
//
// The order of the checks is the AGENTS.md security contract: the
// session is verified before the form body is parsed, and a non-admin's
// member_id is coerced to their own member id rather than honored.
func (h *Handler) handleLeaveProposalCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	r.Body = http.MaxBytesReader(w, r.Body, maxLeaveFormBytes)

	// A missing session is a hard 401 — the form body is never read.
	user, ok := auth.GetUserFromContext(ctx)
	if !ok || user == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	if err := r.ParseForm(); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return
	}

	isAdmin := auth.IsAdminSession(user)

	// Non-admins file for themselves; the form value is ignored.
	memberID := r.FormValue("member_id")
	if !isAdmin {
		memberID = h.resolveMemberID(ctx, user.Email)
		if memberID == "" {
			http.Error(w, "no team member record for current user", http.StatusForbidden)
			return
		}
	}

	startDate := r.PostForm.Get("start_date")
	endDate := r.PostForm.Get("end_date")
	leaveType := r.FormValue("leave_type")
	note := strings.TrimSpace(r.FormValue("note"))

	if err := h.validateLeaveProposal(ctx, memberID, startDate, endDate, isAdmin); err != nil {
		h.renderLeaveProposalError(w, r, err.Error(), memberID, startDate, endDate, leaveType, note)
		return
	}

	if _, err := h.db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  memberID,
		StartDate: startDate,
		EndDate:   endDate,
		LeaveType: leaveType,
		Note:      note,
		Status:    database.LeaveProposalStatusProposed,
	}); err != nil {
		h.renderLeaveProposalError(w, r, err.Error(), memberID, startDate, endDate, leaveType, note)
		return
	}

	SetFlash(w, r, "/", Flash{
		Kind:      FlashKindReportLeaveSubmitted,
		StartDate: startDate,
		EndDate:   endDate,
	})
}

// validateLeaveProposal checks a proposed range against the rules:
// valid dates, the planning horizon, and no overlap with the member's
// existing leave or pending proposals.
//
// Admins may backdate a request (recording an absence that already
// happened); members may not.
func (h *Handler) validateLeaveProposal(ctx context.Context, memberID, startDate, endDate string, isAdmin bool) error {
	if err := validateLeaveDates(startDate, endDate); err != nil {
		return err
	}

	today := time.Now().UTC().Format("2006-01-02")
	if !isAdmin && startDate < today {
		return errLeaveProposalInPast
	}

	horizon := time.Now().UTC().AddDate(0, h.leavePlanningHorizonMonths(), 0).Format("2006-01-02")
	if startDate > horizon {
		return errLeaveProposalBeyondHorizon
	}

	// The member must not already be away for those dates, and must
	// not have another request open for them.
	overlapsLeave, err := h.db.HasOverlappingLeave(ctx, memberID, startDate, endDate)
	if err != nil {
		return err
	}
	if overlapsLeave {
		return errLeaveProposalOverlapLeave
	}

	overlapsProposal, err := h.db.HasOverlappingLeaveProposal(ctx, memberID, startDate, endDate)
	if err != nil {
		return err
	}
	if overlapsProposal {
		return errLeaveProposalOverlapProps
	}

	return nil
}

// leavePlanningHorizonMonths returns how far ahead leave may be
// proposed. A handler built without the config falls back to the
// documented default.
func (h *Handler) leavePlanningHorizonMonths() int {
	if h.leavePlanningMonths > 0 {
		return h.leavePlanningMonths
	}
	return defaultLeavePlanningMonths
}

// renderLeaveProposalError re-renders the proposal form with the
// reason it was refused. The status code travels with the page so the
// caller (and the raw-HTTP safety net) can see the failure.
func (h *Handler) renderLeaveProposalError(w http.ResponseWriter, r *http.Request, errMsg, memberID, startDate, endDate, leaveType, note string) {
	ctx := r.Context()
	data := map[string]any{
		"Template": "leave_report",
	}
	if user, ok := auth.GetUserFromContext(ctx); ok {
		data["User"] = user
		data["IsAdmin"] = auth.IsAdminSession(user)
		if !auth.IsAdminSession(user) {
			data["SelfMemberID"] = h.resolveMemberID(ctx, user.Email)
		}
	}

	members, err := h.db.GetActiveTeamMembers(ctx)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}
	data["Members"] = members
	data["Error"] = errMsg
	data["SelectedMemberID"] = memberID
	data["StartDate"] = startDate
	data["EndDate"] = endDate
	data["Note"] = note
	if leaveType == "" {
		leaveType = database.LeaveTypeLeave
	}
	data["SelectedLeaveType"] = leaveType

	w.WriteHeader(http.StatusBadRequest)
	if err := h.tmpl.ExecuteTemplate(w, "leave_report.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// handleLeaveImpact renders the impact strip for a proposed range: how
// many people are on site each day, what the request would do to that
// number, and the floor the team keeps.
//
// It is advisory — the numbers never block anything.
func (h *Handler) handleLeaveImpact(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	user, ok := auth.GetUserFromContext(ctx)
	if !ok || user == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	memberID := r.URL.Query().Get("member_id")
	if !auth.IsAdminSession(user) {
		memberID = h.resolveMemberID(ctx, user.Email)
	}

	days, err := h.buildGuidance(ctx, GuidanceInput{
		MemberID:  memberID,
		StartDate: r.URL.Query().Get("start_date"),
		EndDate:   r.URL.Query().Get("end_date"),
	})
	if err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return
	}

	data := map[string]any{
		"Template": "leave_impact",
		"Days":     days,
	}
	if err := h.tmpl.ExecuteTemplate(w, "leave_impact.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}
