package web

import (
	"context"
	"net/http"
	"net/url"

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
	// request belongs to. The admin's reason was written for those
	// two, so the rest of the team sees the shape of the request and
	// not its wording.
	CanSeeDetails bool
}

// handleLeavePlanningRedirect sends the retired planning board's
// readers to the one home for the leave domain: the requests page,
// whose chart covers the whole horizon and whose month zoom is the
// board's view. A link into a month of the board lands on the month
// view of the chart rather than on the default week.
func (h *Handler) handleLeavePlanningRedirect(w http.ResponseWriter, r *http.Request) {
	target := "/leave/requests"
	if r.URL.Query().Get("month") != "" {
		target += "?zoom=month"
	}
	http.Redirect(w, r, target, http.StatusMovedPermanently)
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

	status := r.URL.Query().Get("status")
	rows := h.leaveRequestRows(ctx, requests, status, selfMemberID, isAdmin)
	myRows, otherRows := splitOwnLeaveRequests(rows, selfMemberID)

	// The chart shows the same requests the list below it shows.
	shown := make([]database.LeaveProposal, 0, len(rows))
	for i := range rows {
		shown = append(shown, rows[i].Request)
	}
	zoom := ganttZoomFor(r)
	rememberGanttZoom(w, r, zoom)
	gantt, err := h.buildLeaveGantt(ctx, shown, "request-", zoom)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}
	// Only the page's own filter is kept; the rest of the query may
	// carry a flash payload that a zoom click must not replay.
	keep := url.Values{}
	if status != "" {
		keep.Set("status", status)
	}
	gantt.ZoomLevels = ganttZoomLinks("/leave/requests", zoom, keep)
	gantt.FillPeriodLinks("/leave/requests", keep)

	data := map[string]any{
		"Template":      "leave_requests",
		"Gantt":         gantt,
		"User":          user,
		"IsAdmin":       isAdmin,
		"Rows":          rows,
		"MyRows":        myRows,
		"OtherRows":     otherRows,
		"Status":        status,
		"PendingCount":  countRequestsByStatus(rows, database.LeaveProposalStatusProposed),
		"ApprovedCount": countRequestsByStatus(rows, database.LeaveProposalStatusApproved),
		"DeniedCount":   countRequestsByStatus(rows, database.LeaveProposalStatusDenied),
	}
	if err := h.tmpl.ExecuteTemplate(w, "leave_requests.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// splitOwnLeaveRequests splits the rows into the reader's own and
// everyone else's. Most visits to the page are about the reader's own
// leave, so their requests come first.
func splitOwnLeaveRequests(rows []leaveRequestRow, selfMemberID string) (mine, others []leaveRequestRow) {
	mine = make([]leaveRequestRow, 0, len(rows))
	others = make([]leaveRequestRow, 0, len(rows))
	for i := range rows {
		if selfMemberID != "" && rows[i].Request.MemberID == selfMemberID {
			mine = append(mine, rows[i])
			continue
		}
		others = append(others, rows[i])
	}
	return mine, others
}

// leaveRequestRows turns the requests into the rows the page shows.
//
// The names are looked up once each, not once per request.
func (h *Handler) leaveRequestRows(ctx context.Context, requests []database.LeaveProposal, status, selfMemberID string, isAdmin bool) []leaveRequestRow {
	memberNames := h.memberNames(ctx)
	userNames := h.db.UserNames(ctx)

	rows := make([]leaveRequestRow, 0, len(requests))
	for i := range requests {
		req := &requests[i]
		if status != "" && req.Status != status {
			continue
		}
		rows = append(rows, leaveRequestRow{
			Request:       *req,
			MemberName:    memberNames[req.MemberID],
			DecidedByName: userNames[req.DecidedBy],
			DecidedAt:     req.DecidedAt,
			CanSeeDetails: isAdmin || (selfMemberID != "" && req.MemberID == selfMemberID),
		})
	}
	return rows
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
