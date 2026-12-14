package web

import (
	"net/http"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
)

// leaveRequestRow is one row of the leave requests page.
type leaveRequestRow struct {
	// Request is the request itself.
	Request database.LeaveProposal
	// MemberName is who asked for it.
	MemberName string
	// DecidedByName is who decided it, empty when it is still pending
	// or the decider is not known.
	DecidedByName string
	// DecidedAt is when it was decided, empty while it is pending.
	DecidedAt string
	// CanSeeDetails is true for an admin and for the member the
	// request belongs to. The free text — the requester's note and the
	// admin's reason — was written for those two, so the rest of the
	// team sees the shape of the request and not its wording.
	CanSeeDetails bool
}

// handleLeaveRequests renders every leave request at once: who asked
// for it, which days, and what became of it.
//
// Every member can read it — the planning board already shows the
// whole team's requests — so the history belongs to everyone too.
func (h *Handler) handleLeaveRequests(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	user, ok := auth.GetUserFromContext(ctx)
	if !ok || user == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	isAdmin := auth.IsAdminSession(user)
	selfMemberID := h.resolveMemberID(ctx, user.Email)

	requests, err := h.db.ListLeaveProposals(ctx)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	// One lookup each for the names, not one per request.
	memberNames := h.memberNames(ctx)
	userNames := h.db.UserNames(ctx)

	status := r.URL.Query().Get("status")
	rows := make([]leaveRequestRow, 0, len(requests))
	for i := range requests {
		req := &requests[i]
		if status != "" && req.Status != status {
			continue
		}
		row := leaveRequestRow{
			Request:       *req,
			MemberName:    memberNames[req.MemberID],
			DecidedByName: userNames[req.DecidedBy],
			DecidedAt:     req.DecidedAt,
			CanSeeDetails: isAdmin || (selfMemberID != "" && req.MemberID == selfMemberID),
		}
		rows = append(rows, row)
	}

	data := map[string]any{
		"Template":      "leave_requests",
		"User":          user,
		"IsAdmin":       isAdmin,
		"Rows":          rows,
		"Status":        status,
		"PendingCount":  countRequestsByStatus(rows, database.LeaveProposalStatusProposed),
		"ApprovedCount": countRequestsByStatus(rows, database.LeaveProposalStatusApproved),
		"DeniedCount":   countRequestsByStatus(rows, database.LeaveProposalStatusDenied),
	}
	if err := h.tmpl.ExecuteTemplate(w, "leave_requests.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// countRequestsByStatus counts the rows in one status.
func countRequestsByStatus(rows []leaveRequestRow, status string) int {
	count := 0
	for i := range rows {
		if rows[i].Request.Status == status {
			count++
		}
	}
	return count
}
