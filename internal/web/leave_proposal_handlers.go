package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/dates"
	"github.com/inful/madhatter/internal/envutil"
	"github.com/inful/madhatter/internal/errreport"
	"github.com/inful/madhatter/internal/notify"
)

// defaultLeavePlanningMonths is how far ahead leave may be proposed
// when LEAVE_PLANNING_MONTHS is not set.
const defaultLeavePlanningMonths = 12

// LeavePlanningHorizonMonths returns how far ahead leave may be
// proposed. The API reads the same number, so the web form and the
// API agree on the horizon.
func LeavePlanningHorizonMonths() int {
	return envutil.Int("LEAVE_PLANNING_MONTHS", defaultLeavePlanningMonths)
}

// The reasons a proposal is refused. They are user-facing, so they
// read as sentences rather than as codes.
var (
	errLeaveProposalInPast        = errors.New("leave cannot start in the past")
	errLeaveProposalBeyondHorizon = errors.New("leave is further ahead than the planning horizon")
	errLeaveProposalTooFarBack    = errors.New("leave starts before the rota's own window")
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

	if err := h.validateLeaveProposal(ctx, memberID, startDate, endDate, isAdmin); err != nil {
		h.renderLeaveProposalError(w, r, leaveProposalMessage(err), memberID, startDate, endDate, leaveType)
		return
	}

	if _, err := h.db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  memberID,
		StartDate: startDate,
		EndDate:   endDate,
		LeaveType: leaveType,
		Status:    database.LeaveProposalStatusProposed,
		// An admin can file a request for another member, so the row
		// has to say who did it.
		CreatedBy: user.UserID,
	}); err != nil {
		h.renderLeaveProposalError(w, r, leaveProposalCreateMessage(err), memberID, startDate, endDate, leaveType)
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
	if err := ValidateLeaveRange(startDate, endDate, isAdmin, h.leavePlanningHorizonMonths()); err != nil {
		return err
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
func (h *Handler) renderLeaveProposalError(w http.ResponseWriter, r *http.Request, errMsg, memberID, startDate, endDate, leaveType string) {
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
	if leaveType == "" {
		leaveType = database.LeaveTypeLeave
	}
	data["SelectedLeaveType"] = leaveType

	// The significant dates that are due soon. The re-render after a
	// refused proposal is a path that is easy to miss, and the block
	// would be silently absent there.
	h.loadSignificantDates(ctx, data)

	w.WriteHeader(http.StatusBadRequest)
	if err := h.tmpl.ExecuteTemplate(w, "leave_report.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// handleLeaveProposalQueue renders the admin's approval queue: every
// pending leave request with the guidance needed to decide it.
func (h *Handler) handleLeaveProposalQueue(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	user, ok := auth.GetUserFromContext(ctx)
	if !ok || user == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if !auth.IsAdminSession(user) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	proposals, err := h.db.ListLeaveProposalsByStatus(ctx, database.LeaveProposalStatusProposed)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	// One lookup for the whole queue: a request per member would be a
	// query per request.
	names := h.memberNames(ctx)

	// The chart shows every request, so the admin sees the approved
	// absences around the ones waiting for a decision.
	allProposals, err := h.db.ListLeaveProposals(ctx)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}
	zoom := ganttZoomFor(r)
	rememberGanttZoom(w, r, zoom)

	// The presence is loaded once for the whole page: the board and
	// the guidance walk the same team, the same leave and the same
	// requests. The page read all four tables twice.
	//
	// The window covers the board's range and the queue's span: a
	// request that reaches past the horizon is still in the queue.
	from, horizonEnd := h.ganttRange()
	loadStart, loadEnd := queueLoadRange(from, horizonEnd, proposals)
	inputs, err := h.loadPlanningInputs(ctx, loadStart, loadEnd)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	gantt, err := h.buildLeaveGanttFrom(inputs, from, horizonEnd, allProposals, "proposal-", zoom)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}
	gantt.ZoomLevels = ganttZoomLinks("/admin/leave/queue", zoom, nil)
	gantt.FillPeriodLinks("/admin/leave/queue", nil)

	// The days the requests share are built once: loading them per
	// request meant a queue of ten requests cost ten times the work
	// for the same days.
	guidance := h.guidanceContextFrom(inputs)

	rows := make([]proposalRow, 0, len(proposals))
	for i := range proposals {
		p := &proposals[i]
		// The rules are asked here too, with the same call the
		// approval makes: a request whose range they refuse cannot
		// be approved, and the admin should not be offered a button
		// that answers with a conflict.
		rangeErr := ValidateLeaveRange(p.StartDate, p.EndDate, true, h.leavePlanningHorizonMonths())
		rows = append(rows, proposalRow{
			Proposal:      *p,
			MemberName:    names[p.MemberID],
			Days:          h.guidanceForProposal(guidance, p),
			StartsIn:      daysUntil(p.StartDate),
			Approvable:    rangeErr == nil,
			BlockedReason: blockedReason(rangeErr),
		})
	}

	data := map[string]any{
		"Template": "leave_queue",
		"User":     user,
		"IsAdmin":  true,
		"Rows":     rows,
		"Gantt":    gantt,
	}
	applyProposalFlash(data, PopFlash(r))
	if err := h.tmpl.ExecuteTemplate(w, "leave_queue.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// queueLoadRange returns the range the page's presence is loaded for:
// the board's range and the span the queue's requests cover. A
// request that reaches past the horizon is still in the queue, and
// the days it covers are still walked.
func queueLoadRange(from, horizonEnd time.Time, proposals []database.LeaveProposal) (time.Time, time.Time) {
	loadStart, loadEnd := from, horizonEnd
	spanStart, spanEnd, ok := queueGuidanceRange(proposals)
	if !ok {
		return loadStart, loadEnd
	}
	if spanStart.Before(loadStart) {
		loadStart = spanStart
	}
	if spanEnd.After(loadEnd) {
		loadEnd = spanEnd
	}
	return loadStart, loadEnd
}

// proposalRow is one request in the approval queue.
type proposalRow struct {
	Proposal   database.LeaveProposal
	MemberName string
	// Days is the guidance for the requested range.
	Days []DayGuidance
	// StartsIn is how many days until the requested range starts.
	StartsIn int
	// Approvable is false when the range rules refuse the request:
	// the approval answers with a conflict, so the button is off.
	Approvable bool
	// BlockedReason says why the rules refuse it.
	BlockedReason string
}

// blockedReason returns the reason a refused range carries, or an
// empty string when the range is fine.
func blockedReason(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// handleLeaveProposalApprove approves a request and materializes it as
// leave. The cover assignment runs afterwards, through the same path
// a reported leave takes.
func (h *Handler) handleLeaveProposalApprove(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	user, ok := auth.GetUserFromContext(ctx)
	if !ok || user == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	proposalID := chi.URLParam(r, "id")
	proposal, err := h.db.GetLeaveProposal(ctx, proposalID)
	if err != nil {
		h.writeProposalError(w, r, err)
		return
	}

	if !auth.IsAdminSession(user) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	if proposal.Status != database.LeaveProposalStatusProposed {
		http.Error(w, "this leave request was already decided", http.StatusConflict)
		return
	}

	// The range rules are checked again here, not only when the
	// request was filed. A request that sat in the queue while the
	// rules moved — or one filed before the backdate bound existed —
	// would otherwise be approved with a range the rules now refuse,
	// and the fill would write rota rows for days outside the rota's
	// window.
	if rangeErr := ValidateLeaveRange(proposal.StartDate, proposal.EndDate, true, h.leavePlanningHorizonMonths()); rangeErr != nil {
		http.Error(w, rangeErr.Error(), http.StatusConflict)
		return
	}

	leaveID, err := h.db.ApproveLeaveProposal(ctx, proposalID, user.UserID)
	if err != nil {
		h.writeProposalError(w, r, err)
		return
	}

	// The cover assignment runs after the leave row exists. A failure
	// here does not undo the approval — the request is already
	// decided — so it is logged and the approval stands. The cover
	// gap heals on the next schedule generation.
	if err := h.maintenance.HandleLeaveChange(ctx, leaveID); err != nil {
		slog.ErrorContext(ctx, "leave approved but the cover assignment failed",
			"leave_id", leaveID, "proposal_id", proposalID, "error", err)
		errreport.Capture(ctx, err)
	}

	// The approval may leave the day below the on-site floor. The
	// conflicting WFH days are withdrawn so the floor holds — and the
	// affected members are told. A withdrawal failure does not undo
	// the approval: the admin already saw the guidance and decided.
	h.withdrawConflictingWFH(ctx, leaveID, user)

	// The proposer hears the outcome.
	h.notifierOrNil().LeaveApproved(ctx, notify.LeaveEvent{
		ProposalID:   proposalID,
		ProposerID:   proposal.MemberID,
		ProposerName: h.memberName(ctx, proposal.MemberID),
		ActorName:    user.Name,
		StartDate:    proposal.StartDate,
		EndDate:      proposal.EndDate,
	})

	zoom := parseGanttZoom(r.FormValue("zoom"))
	SetFlash(w, r, "/admin/leave/queue?zoom="+string(zoom), Flash{
		Kind:      FlashKindLeaveProposalApproved,
		StartDate: proposal.StartDate,
		EndDate:   proposal.EndDate,
	})
}

// withdrawConflictingWFH frees the WFH days that clash with the
// newly approved leave.
//
// A failure here is logged and reported, but it does not undo the
// approval: the request was decided, and the guidance the admin saw
// is what the day looks like now.
func (h *Handler) withdrawConflictingWFH(ctx context.Context, leaveID string, user *sqlc.GetSessionByTokenRow) {
	if h.wfhService == nil {
		return
	}

	leave, err := h.db.GetLeaveByID(ctx, leaveID)
	if err != nil {
		slog.ErrorContext(ctx, "could not load the approved leave for the WFH conflict check",
			"leave_id", leaveID, "error", err)
		errreport.Capture(ctx, err)
		return
	}

	withdrawn, err := h.wfhService.WithdrawWFHConflictingWithLeave(ctx, *leave, user.UserID, user.Name)
	if err != nil {
		slog.ErrorContext(ctx, "could not withdraw the WFH that conflicts with the approved leave",
			"leave_id", leaveID, "withdrawn", len(withdrawn), "error", err)
		errreport.Capture(ctx, err)
		return
	}
	if len(withdrawn) > 0 {
		slog.InfoContext(ctx, "withdrew WFH days that conflicted with the approved leave",
			"leave_id", leaveID, "count", len(withdrawn))
	}
}

// handleLeaveProposalDeny declines a request. The reason is stored on
// the request and shown to the proposer.
func (h *Handler) handleLeaveProposalDeny(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	user, ok := auth.GetUserFromContext(ctx)
	if !ok || user == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	proposalID := chi.URLParam(r, "id")
	proposal, err := h.db.GetLeaveProposal(ctx, proposalID)
	if err != nil {
		h.writeProposalError(w, r, err)
		return
	}

	if !auth.IsAdminSession(user) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	if proposal.Status != database.LeaveProposalStatusProposed {
		http.Error(w, "this leave request was already decided", http.StatusConflict)
		return
	}

	reason := strings.TrimSpace(r.FormValue("denial_reason"))
	if utf8.RuneCountInString(reason) > maxDenialReasonLength {
		http.Error(w, fmt.Sprintf("the reason is too long — at most %d characters", maxDenialReasonLength), http.StatusBadRequest)
		return
	}
	if err := h.db.TransitionLeaveProposal(ctx, proposalID,
		database.LeaveProposalStatusProposed,
		database.LeaveProposalStatusDenied,
		user.UserID, reason); err != nil {
		h.writeProposalError(w, r, err)
		return
	}

	// The proposer hears the outcome, with the reason.
	h.notifierOrNil().LeaveDenied(ctx, notify.LeaveEvent{
		ProposalID:   proposalID,
		ProposerID:   proposal.MemberID,
		ProposerName: h.memberName(ctx, proposal.MemberID),
		ActorName:    user.Name,
		StartDate:    proposal.StartDate,
		EndDate:      proposal.EndDate,
		DenialReason: reason,
	})

	zoom := parseGanttZoom(r.FormValue("zoom"))
	SetFlash(w, r, "/admin/leave/queue?zoom="+string(zoom), Flash{
		Kind:      FlashKindLeaveProposalDenied,
		StartDate: proposal.StartDate,
		EndDate:   proposal.EndDate,
	})
}

// maxDenialReasonLength is how long a denial reason may be.
//
// The reason goes into the database and into the email the proposer
// reads. A megabyte of text in an email is not a reason, it is a way
// to fill the outbox.
//
// The length matches the maxlength the form declares, so the browser
// refuses the same text the server does.
const maxDenialReasonLength = 200

// handleLeaveProposalCancel withdraws a request. The proposer may
// cancel their own; an admin may cancel anyone's.
func (h *Handler) handleLeaveProposalCancel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	user, ok := auth.GetUserFromContext(ctx)
	if !ok || user == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	proposalID := chi.URLParam(r, "id")
	proposal, err := h.db.GetLeaveProposal(ctx, proposalID)
	if err != nil {
		h.writeProposalError(w, r, err)
		return
	}

	isAdmin := auth.IsAdminSession(user)
	if !isAdmin && proposal.MemberID != h.resolveMemberID(ctx, user.Email) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	if proposal.Status != database.LeaveProposalStatusProposed {
		http.Error(w, "this leave request was already decided", http.StatusConflict)
		return
	}

	if err := h.db.TransitionLeaveProposal(ctx, proposalID,
		database.LeaveProposalStatusProposed,
		database.LeaveProposalStatusCancelled,
		user.UserID, ""); err != nil {
		h.writeProposalError(w, r, err)
		return
	}

	// An admin works from the queue, a member from their own leave
	// page; the outcome lands where they are looking.
	basePath := "/leave/manage"
	if isAdmin {
		basePath = "/admin/leave/queue"
	}
	SetFlash(w, r, basePath, Flash{
		Kind:      FlashKindLeaveProposalCancelled,
		StartDate: proposal.StartDate,
		EndDate:   proposal.EndDate,
	})
}

// leaveProposalCreateMessage maps the failure of the request insert
// onto the message the form shows.
//
// The raw error would put the database's own words on the page --
// "UNIQUE constraint failed: leave_proposals.member_id,
// leave_proposals.start_date (2067)" -- which tells the reader the
// schema and nothing about what to do next.
func leaveProposalCreateMessage(err error) string {
	switch {
	case errors.Is(err, database.ErrMemberNotFound):
		return "The team member is not on file."
	case errors.Is(err, database.ErrLeaveOverlap):
		return "These dates overlap an existing absence."
	default:
		return "The request could not be filed — please try again."
	}
}

// leaveProposalMessage maps a refusal from the range rules onto the
// message the form shows.
//
// The rules have their own wording, and that wording is what the
// reader needs. A failure on our side -- a locked database, a
// constraint -- gets a fixed message instead, so the page never shows
// the database's own words.
func leaveProposalMessage(err error) string {
	switch {
	case errors.Is(err, errLeaveInvalidStartDate),
		errors.Is(err, errLeaveInvalidEndDate),
		errors.Is(err, errLeaveEndBeforeStart),
		errors.Is(err, errLeaveTooLong),
		errors.Is(err, errLeaveProposalInPast),
		errors.Is(err, errLeaveProposalBeyondHorizon),
		errors.Is(err, errLeaveProposalTooFarBack),
		errors.Is(err, errLeaveProposalOverlapLeave),
		errors.Is(err, errLeaveProposalOverlapProps):
		return err.Error()
	default:
		return "The request could not be checked — please try again."
	}
}

// writeProposalError maps a domain error onto its HTTP status.
func (h *Handler) writeProposalError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, database.ErrDatabaseBusy):
		http.Error(w, "another decision is in progress — reload the queue and try again", http.StatusConflict)
	case errors.Is(err, database.ErrLeaveProposalNotFound):
		http.Error(w, "leave request not found", http.StatusNotFound)
	case errors.Is(err, database.ErrLeaveProposalStateConflict):
		http.Error(w, "this leave request was already decided", http.StatusConflict)
	case errors.Is(err, database.ErrLeaveOverlap):
		http.Error(w, "these dates overlap existing leave", http.StatusConflict)
	default:
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// daysUntil is how many days from today until the given date.
func daysUntil(date string) int {
	target, err := time.Parse("2006-01-02", date)
	if err != nil {
		return 0
	}
	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	return int(target.Sub(today).Hours() / dates.HoursPerDay)
}

// applyProposalFlash writes the decision outcome into the template
// data so the queue can show it.
func applyProposalFlash(data map[string]any, f *Flash) {
	if f == nil {
		return
	}
	if f.Kind == FlashKindLeaveProposalApproved {
		data["ProposalApproved"] = true
	}
	if f.Kind == FlashKindLeaveProposalDenied {
		data["ProposalDenied"] = true
	}
	if f.Kind == FlashKindLeaveProposalCancelled {
		data["ProposalCancelled"] = true
	}
	if f.Kind == FlashKindLeaveProposalApproved || f.Kind == FlashKindLeaveProposalDenied ||
		f.Kind == FlashKindLeaveProposalCancelled {
		data["ProposalStartDate"] = f.StartDate
		data["ProposalEndDate"] = f.EndDate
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

	startDate := r.URL.Query().Get("start_date")
	endDate := r.URL.Query().Get("end_date")

	// The preview is asked for on every change of the form, including
	// the changes where the dates are not filled in yet. An unfinished
	// range is not a bad request — it is nothing to show yet.
	if startDate == "" || endDate == "" {
		h.renderLeaveImpact(w, r, nil)
		return
	}

	days, err := h.buildGuidance(ctx, GuidanceInput{
		MemberID:  memberID,
		StartDate: startDate,
		EndDate:   endDate,
	})
	if err != nil {
		// A range that makes no sense (the end before the start) is
		// still not an error: show nothing and let the form sort it out.
		h.renderLeaveImpact(w, r, nil)
		return
	}

	h.renderLeaveImpact(w, r, days)
}

// renderLeaveImpact renders the impact strip. With no days it renders
// the hint instead of an empty table.
func (h *Handler) renderLeaveImpact(w http.ResponseWriter, r *http.Request, days []DayGuidance) {
	data := map[string]any{
		"Template": "leave_impact",
		"Days":     days,
	}
	if err := h.tmpl.ExecuteTemplate(w, "leave_impact.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}
