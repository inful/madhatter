package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/rota"
)

// enrichedLeave is the per-row payload the leave_management template
// consumes: a LeaveRecord plus a denormalised member name.
type enrichedLeave struct {
	Leave      database.LeaveRecord
	MemberName string
}

func (h *Handler) handleLeaveReport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := map[string]any{
		"Template": "leave_report",
	}

	// Add user info to data.
	if user, ok := auth.GetUserFromContext(ctx); ok {
		data["User"] = user
		data["IsAdmin"] = auth.IsAdminSession(user)
		// Non-admins can only report leave for themselves; surface
		// the resolved self member id so the form can render a
		// disabled "you" field instead of the team picker.
		if !auth.IsAdminSession(user) {
			data["SelfMemberID"] = h.resolveMemberID(ctx, user.Email)
		}
	}

	if r.Method == http.MethodPost {
		// A reported range is a request, not leave: it becomes a
		// proposal and waits for an admin to approve it.
		h.handleLeaveProposalCreate(w, r)
		return
	}

	h.renderLeaveReportForm(w, r, data, "", "", "", "", "")
}

func (h *Handler) renderLeaveReportForm(w http.ResponseWriter, r *http.Request, data map[string]any, errMsg, memberID, startDate, endDate, leaveType string) {
	ctx := r.Context()

	members, err := h.db.GetActiveTeamMembers(ctx)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	data["Members"] = members

	// The significant dates that are due soon — the leave deadline
	// above all. The form is where a colleague acts on one.
	h.loadSignificantDates(ctx, data)

	if errMsg != "" {
		data["Error"] = errMsg
		data["SelectedMemberID"] = memberID
		data["StartDate"] = startDate
		data["EndDate"] = endDate
		// Default to plain leave so the dropdown renders cleanly when
		// the form is re-rendered without a prior user choice.
		if leaveType == "" {
			leaveType = database.LeaveTypeLeave
		}
		data["SelectedLeaveType"] = leaveType
	}

	if err := h.tmpl.ExecuteTemplate(w, "leave_report.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// The reasons a leave range is refused. They are user-facing, so they
// read as sentences rather than as codes, and they are sentinels so the
// caller can tell them apart from a failure on our side.
var (
	errLeaveInvalidStartDate = errors.New("invalid start_date format, expected YYYY-MM-DD")
	errLeaveInvalidEndDate   = errors.New("invalid end_date format, expected YYYY-MM-DD")
	errLeaveEndBeforeStart   = errors.New("end_date must be on or after start_date")
	errLeaveTooLong          = fmt.Errorf("the leave is too long — at most %d days", rota.MaxScheduleRangeDays)
)

// validateLeaveDates validates leave date strings, their ordering and
// their length.
//
// The length bound is the one the schedule generator uses: an absence
// that runs for years is not an absence, and the engine would assign a
// cover for every business day of it -- a request for a year of leave
// is 260 covers, and a request for leave until 2099 is 73,000.
func validateLeaveDates(startDate, endDate string) error {
	const dateLayout = "2006-01-02"

	startTime, err := time.Parse(dateLayout, startDate)
	if err != nil {
		return errLeaveInvalidStartDate
	}

	endTime, err := time.Parse(dateLayout, endDate)
	if err != nil {
		return errLeaveInvalidEndDate
	}

	if endTime.Before(startTime) {
		return errLeaveEndBeforeStart
	}

	if endTime.Sub(startTime) > rota.MaxScheduleRangeDays*24*time.Hour {
		return errLeaveTooLong
	}

	return nil
}

// ValidateLeaveRange checks a leave range against the rules that every
// path that writes leave shares.
//
// The create path and the edit path write the same kind of row, so
// they answer to the same rules: a member may not backdate an absence
// and nobody may reach past the planning horizon. An admin may record
// an absence that already happened, but the horizon still applies.
//
// It is exported because the REST API writes the same rows and had
// its own, looser copy of the rules: its update path validated
// nothing at all, so a leave of a hundred years was accepted and the
// engine then walked every day of it on every leave change.
//
// Without the shared helper the edit path accepted a two-year-old
// range or one past the horizon, so a member could rewrite the board
// by editing a row.
func ValidateLeaveRange(startDate, endDate string, isAdmin bool, horizonMonths int) error {
	return validateLeaveRange(startDate, endDate, isAdmin, false, horizonMonths)
}

// validateLeaveRange is the rule set behind ValidateLeaveRange.
//
// unchanged says that the submitted range is the range the row
// already has. The backdate rule is then not a backdate: the absence
// started before, and the edit only changes what the row is (its
// type, its member). The rule still bites on any range that moves.
func validateLeaveRange(startDate, endDate string, isAdmin, unchanged bool, horizonMonths int) error {
	if err := validateLeaveDates(startDate, endDate); err != nil {
		return err
	}

	today := time.Now().UTC().Format("2006-01-02")
	if !unchanged && startDate < today {
		if !isAdmin {
			return errLeaveProposalInPast
		}
		// An admin may correct a date, but not write a leave into
		// the distant past: approving one fills the rota for those
		// days, and the rota keeps a rolling window — the days
		// before it are not the rota's to fill.
		oldest := time.Now().UTC().AddDate(0, 0, -database.LeaveRetentionDays).Format("2006-01-02")
		if startDate < oldest {
			return errLeaveProposalTooFarBack
		}
	}

	horizon := time.Now().UTC().AddDate(0, horizonMonths, 0).Format("2006-01-02")
	if startDate > horizon {
		return errLeaveProposalBeyondHorizon
	}

	return nil
}

func (h *Handler) handleLeaveManagement(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := map[string]any{
		"Template": "leave_management",
	}

	// The session check is strict: the route sits under the auth
	// middleware, but the handler does not fall through to the
	// unprotected page when the session is missing.
	user, ok := auth.GetUserFromContext(ctx)
	if !ok || user == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	isAdmin := auth.IsAdminSession(user)
	data["User"] = user
	data["IsAdmin"] = isAdmin

	// Non-admins see only their own leave; admins see everyone's.
	// The DB query is the same — we just narrow the result set in
	// the handler so the existing /leave/report flow and the past-
	// period purge still operate on the full table.
	scopeMemberID := ""
	if !isAdmin {
		scopeMemberID = h.resolveMemberID(ctx, user.Email)
		if scopeMemberID == "" {
			// Not a team member — the page is empty for them.
			data["Leaves"] = []enrichedLeave{}
			data["Members"] = []database.TeamMember{}
			data["SelfMemberID"] = ""
			if err := h.tmpl.ExecuteTemplate(w, "leave_management.html", data); err != nil {
				httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
			}
			return
		}
		data["SelfMemberID"] = scopeMemberID
	}

	leaves, err := h.loadLeaveRowsForScope(ctx, scopeMemberID)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	// Every team member, for the member-name lookup. The template
	// uses the list for the edit modal (admin only) — the active
	// ones, since a colleague who has left is not someone a leave can
	// be moved to. A failure here must not reach the page: every
	// leave row would read "Unknown" and the page would look normal.
	//
	// The names come from the whole list, not the active one: a leave
	// belonging to a colleague who has since been deactivated read
	// "Unknown", because the active list does not carry them.
	allMembers, err := h.db.GetAllTeamMembers(ctx)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}
	data["Members"] = activeMembers(allMembers)
	data["Leaves"] = h.enrichLeavesWithNames(ctx, leaves, allMembers)

	// The pending leave requests the caller may see: their own, or
	// everyone's for an admin.
	proposals, err := h.loadProposalsForScope(ctx, scopeMemberID)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}
	data["Proposals"] = proposals

	// The outcome of a withdrawal lands here.
	applyProposalCancelledFlash(data, PopFlash(r))

	if err := h.tmpl.ExecuteTemplate(w, "leave_management.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// applyProposalCancelledFlash writes the outcome of a withdrawal into
// the template data.
func applyProposalCancelledFlash(data map[string]any, f *Flash) {
	if f == nil || f.Kind != FlashKindLeaveProposalCancelled {
		return
	}
	data["ProposalCancelled"] = true
	data["ProposalStartDate"] = f.StartDate
	data["ProposalEndDate"] = f.EndDate
}

// loadProposalsForScope returns the pending leave requests visible to
// the current user: all of them for an admin, only the caller's own
// for everyone else.
func (h *Handler) loadProposalsForScope(ctx context.Context, scopeMemberID string) ([]proposalRow, error) {
	pending, err := h.db.ListLeaveProposalsByStatus(ctx, database.LeaveProposalStatusProposed)
	if err != nil {
		return nil, err
	}

	// The names are looked up once, not once per request: memberName
	// is a query per member id, and the page carries every pending
	// request.
	names := h.memberNames(ctx)

	rows := make([]proposalRow, 0, len(pending))
	for i := range pending {
		p := &pending[i]
		if scopeMemberID != "" && p.MemberID != scopeMemberID {
			continue
		}
		rows = append(rows, proposalRow{
			Proposal:   *p,
			MemberName: names[p.MemberID],
			StartsIn:   daysUntil(p.StartDate),
		})
	}
	return rows, nil
}

// loadLeaveRowsForScope returns the leave rows visible to the
// current user: all rows for admins, only the user's own for
// non-admins. Extracted from handleLeaveManagement so the cyclop
// budget on the page handler stays under control.
func (h *Handler) loadLeaveRowsForScope(ctx context.Context, scopeMemberID string) ([]database.LeaveRecord, error) {
	if scopeMemberID == "" {
		return h.db.GetLeaveRecords(ctx)
	}
	// The query is scoped, not filtered in Go: the page loaded every
	// leave row in the table and dropped the ones that were not the
	// caller's, so a member's own page read the whole history.
	return h.db.GetLeaveRecordsByMember(ctx, scopeMemberID)
}

// activeMembers returns the members who are still in the team.
func activeMembers(members []database.TeamMember) []database.TeamMember {
	out := make([]database.TeamMember, 0, len(members))
	for _, m := range members {
		if m.IsActive {
			out = append(out, m)
		}
	}
	return out
}

// enrichLeavesWithNames joins the leave rows with their member
// records to populate the MemberName field the template displays.
// Extracted from handleLeaveManagement for the same reason as
// loadLeaveRowsForScope.
func (h *Handler) enrichLeavesWithNames(_ context.Context, leaves []database.LeaveRecord, members []database.TeamMember) []enrichedLeave {
	names := make(map[string]string, len(members))
	for _, m := range members {
		names[m.ID] = m.Name
	}
	out := make([]enrichedLeave, 0, len(leaves))
	for i := range leaves {
		name := "Unknown"
		if n, ok := names[leaves[i].MemberID]; ok {
			name = n
		}
		out = append(out, enrichedLeave{Leave: leaves[i], MemberName: name})
	}
	return out
}

func (h *Handler) handleLeaveEdit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	leaveID := chi.URLParam(r, "id")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Authorize FIRST: only the leave's owner or an admin may edit.
	// The ownership check happens on the loaded row, before any form
	// parsing or DB write, so a non-admin poking at the URL never
	// touches a row they don't own.
	existing, user, ok := h.loadLeaveForMutation(w, r, leaveID, "edit")
	if !ok {
		return
	}
	isAdmin := auth.IsAdminSession(user)
	selfMemberID := h.resolveMemberID(ctx, user.Email)

	// Parse and validate the form body.
	memberID, startDate, endDate, leaveType, ok := parseLeaveEditForm(w, r, isAdmin, selfMemberID, existing, h.leavePlanningHorizonMonths())
	if !ok {
		return
	}

	// The dates the leave has now, before the edit moves it: the
	// covers on those days go stale and must be reconciled.
	oldStartDate := existing.StartDate.Format("2006-01-02")
	oldEndDate := existing.EndDate.Format("2006-01-02")

	// The new dates must not overlap another leave of the same
	// member. The row being edited is excluded: a leave always
	// overlaps itself.
	if !h.leaveEditHasNoOverlap(w, r, memberID, startDate, endDate, leaveID) {
		return
	}

	// existing (loaded during the auth check above) carries the row's
	// status, which is managed by the scheduling engine and must be
	// preserved across an edit.
	if err := h.db.UpdateLeaveRecord(ctx, leaveID, memberID, startDate, endDate, existing.Status, leaveType); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	// Handle leave change using maintenance service.
	if err := h.maintenance.HandleLeaveEdit(ctx, leaveID, oldStartDate, oldEndDate); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	http.Redirect(w, r, "/leave/manage", http.StatusSeeOther)
}

// leaveEditHasNoOverlap reports whether the edited leave may take
// the given dates: it must not overlap another leave of the same
// member. The row being edited is excluded — a leave always
// overlaps itself.
//
// It writes the response and returns false when the dates clash, so
// the caller can just return.
func (h *Handler) leaveEditHasNoOverlap(w http.ResponseWriter, r *http.Request, memberID, startDate, endDate, leaveID string) bool {
	overlaps, err := h.db.HasOverlappingLeaveExcluding(r.Context(), memberID, startDate, endDate, leaveID)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return false
	}
	if overlaps {
		http.Error(w, "these dates overlap existing leave", http.StatusConflict)
		return false
	}
	return true
}

// parseLeaveEditForm parses the edit form body, validates the
// inputs, and returns the values the handler needs. Extracted from
// handleLeaveEdit so the parent function stays under the cyclop 10
// budget. On validation failure it writes the error to w and returns
// ok=false so the caller can just `return`.
//
// existing is the row being edited: its dates say what the leave
// looks like now, and its leave_type is the fallback when the form
// doesn't send one (older clients, hand-rolled curl), so an edit
// doesn't silently reset the type to plain leave.
//
// horizonMonths is how far ahead leave may be recorded. The edit path
// answers to the same range rules as the create path, so a member
// cannot edit their absence into a two-year-old range or one past the
// planning horizon.
func parseLeaveEditForm(w http.ResponseWriter, r *http.Request, isAdmin bool, selfMemberID string, existing *database.LeaveRecord, horizonMonths int) (memberID, startDate, endDate, leaveType string, ok bool) {
	if err := r.ParseForm(); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return "", "", "", "", false
	}

	// For non-admins, force the leave's member to themselves so a
	// tampered form value can't re-route the leave to someone else.
	memberID = strings.TrimSpace(r.PostForm.Get("member_id"))
	if !isAdmin {
		memberID = selfMemberID
	}
	if memberID == "" && isAdmin {
		// The admin's form lists the ACTIVE members only. A
		// colleague an admin deactivated is not on the list, so the
		// browser submits no member at all — the row keeps its own.
		memberID = existing.MemberID
	}
	startDate = strings.TrimSpace(r.PostForm.Get("start_date"))
	endDate = strings.TrimSpace(r.PostForm.Get("end_date"))
	leaveType = strings.TrimSpace(r.PostForm.Get("leave_type"))
	if leaveType == "" {
		leaveType = existing.LeaveType
	}

	if memberID == "" {
		http.Error(w, "member_id cannot be empty", http.StatusBadRequest)
		return "", "", "", "", false
	}
	if startDate == "" {
		http.Error(w, "start_date cannot be empty", http.StatusBadRequest)
		return "", "", "", "", false
	}
	if endDate == "" {
		http.Error(w, "end_date cannot be empty", http.StatusBadRequest)
		return "", "", "", "", false
	}

	// The dates the leave has now.
	rng := leaveEditRange{
		Start:    startDate,
		End:      endDate,
		OldStart: existing.StartDate.Format("2006-01-02"),
		OldEnd:   existing.EndDate.Format("2006-01-02"),
	}

	if !leaveEditRangeAllowed(w, r, isAdmin, rng, horizonMonths) {
		return "", "", "", "", false
	}

	return memberID, startDate, endDate, leaveType, true
}

// leaveEditRange is the date range of an edit: the dates the form
// submitted and the dates the row has.
type leaveEditRange struct {
	Start    string
	End      string
	OldStart string
	OldEnd   string
}

// unchanged reports whether the submitted range is the row's own
// range: the edit changes what the leave is, not when it is.
func (r leaveEditRange) unchanged() bool {
	return r.Start == r.OldStart && r.End == r.OldEnd
}

// leaveEditRangeAllowed applies the two rules the edit path adds on
// top of the shared range rules. It writes the refusal to w and
// returns false when the edit is not allowed.
//
// A member may not MOVE their own leave. The absence they have is
// the absence that was approved, and this path writes the row
// directly: no request, no admin, no decision. It would also skip the
// on-site floor, whose guard (the WFH days withdrawn to keep it) runs
// on the approve path only.
//
// The refusal comes before the range rules: a member who tries to
// move a leave that has already started used to get the bare 400 of
// the backdate rule, which says nothing about the rule they actually
// hit.
//
// The ownership check already happened, on the loaded row and before
// the form was read, so this refusal is a rule about the change, not
// about who may write.
func leaveEditRangeAllowed(w http.ResponseWriter, r *http.Request, isAdmin bool, rng leaveEditRange, horizonMonths int) bool {
	if !isAdmin && !rng.unchanged() {
		http.Error(w, "you cannot change the dates of your own leave — file a leave request instead", http.StatusForbidden)
		return false
	}

	// The range rules. A range that is the row's own range is not a
	// backdate: the absence started before, and the edit only
	// changes what the row is.
	if err := validateLeaveRange(rng.Start, rng.End, isAdmin, rng.unchanged(), horizonMonths); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return false
	}

	return true
}

func (h *Handler) handleLeaveDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	leaveID := chi.URLParam(r, "id")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Authorize FIRST: only the leave's owner or an admin may delete.
	if _, _, ok := h.loadLeaveForMutation(w, r, leaveID, "delete"); !ok {
		return
	}

	if err := h.maintenance.HandleLeaveDelete(ctx, leaveID); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	http.Redirect(w, r, "/leave/manage", http.StatusSeeOther)
}

// loadLeaveForMutation loads the leave row and checks that the
// session may change it.
//
// The ownership check happens on the loaded row, before any form
// parsing or DB write, so a non-admin poking at the URL never touches
// a row they don't own. A missing session is a hard 401 (the
// safeRequireAuth middleware guarantees a user in production; this is
// defense in depth against middleware bypass or future refactors), a
// leave that is not there is a 404, and someone else's row is a 403.
//
// The action names the verb in the refusal message, so the reader
// knows which action was refused.
func (h *Handler) loadLeaveForMutation(w http.ResponseWriter, r *http.Request, leaveID, action string) (*database.LeaveRecord, *sqlc.GetSessionByTokenRow, bool) {
	ctx := r.Context()
	user, ok := auth.GetUserFromContext(ctx)
	if !ok || user == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return nil, nil, false
	}

	existing, err := h.db.GetLeaveByID(ctx, leaveID)
	if err != nil {
		// A leave that is not there is a 404, not a server fault.
		if errors.Is(err, database.ErrLeaveNotFound) {
			http.Error(w, "leave record not found", http.StatusNotFound)
			return nil, nil, false
		}
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return nil, nil, false
	}

	selfMemberID := h.resolveMemberID(ctx, user.Email)
	if !canMutateLeave(selfMemberID, existing.MemberID, auth.IsAdminSession(user)) {
		http.Error(w, "you can only "+action+" your own leave records", http.StatusForbidden)
		return nil, nil, false
	}
	return existing, user, true
}

// canMutateLeave reports whether the session member (sessionMemberID)
// is allowed to edit/delete the leave record owned by
// ownerMemberID. Admins can mutate any row; everyone else can only
// mutate their own.
func canMutateLeave(sessionMemberID string, ownerMemberID string, isAdmin bool) bool {
	if isAdmin {
		return true
	}
	return sessionMemberID != "" && sessionMemberID == ownerMemberID
}

// handleLeaveReportSick serves the same-day "someone called in sick"
// form. Visible to every authenticated user: a non-admin user can
// register a leave row for a *different* team member pinned to
// today's date, while admins continue to use the unrestricted
// /leave/report flow for arbitrary dates. The date lock is what
// scopes the relaxation — start_date == end_date == today is
// enforced on POST regardless of the form's hidden inputs, so a
// tampered request cannot file a leave for a future or past day.
//
// This is a *create* path that intentionally widens who can act on
// whose behalf relative to /leave/report, so it carries the same
// per-user-data mutation safeguards as the rest of the leave code:
// 401 on a missing session, ownership-checked re-rendering on bad
// input, and a duplicate guard so a non-admin doesn't accidentally
// stack rows.
func (h *Handler) handleLeaveReportSick(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := map[string]any{
		"Template": "leave_report_sick",
	}

	if user, ok := auth.GetUserFromContext(ctx); ok {
		data["User"] = user
		data["IsAdmin"] = auth.IsAdminSession(user)
	}

	// UTC: the sick-leave form's day must be the day the rest of the
	// app means by today (the rota, the calendar feeds, the leave
	// request path), or the two paths disagree for an hour a day.
	today := time.Now().UTC().Format("2006-01-02")

	if r.Method == http.MethodPost {
		h.handleLeaveReportSickPost(w, r, data, today)
		return
	}

	h.renderLeaveReportSickForm(w, r, data, sickLeaveFormValues{Today: today})
}

// handleLeaveReportSickPost writes the sick-leave-for-someone-else
// row. Extracted from handleLeaveReportSick so the page handler
// stays under the cyclop 10 budget. On success it runs the same
// maintenance path as /leave/report so cover assignment runs.
//
// The leave_type is hardcoded to LeaveTypeLeave — the same-day sick
// path doesn't take a type selector, and any leave_type POSTed by a
// tamper-prone client is silently overridden. The /leave/report flow
// keeps the type selector; the relax-only-for-sick use case doesn't
// need it.
func (h *Handler) handleLeaveReportSickPost(w http.ResponseWriter, r *http.Request, data map[string]any, today string) {
	ctx := r.Context()

	// Per AGENTS.md, a missing session is a hard 401 — the safeRequireAuth
	// middleware guarantees a user in production; this is defense in depth
	// against middleware bypass or future refactors.
	user, ok := auth.GetUserFromContext(ctx)
	if !ok || user == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	memberID, ok := parseSickLeaveForm(w, r)
	if !ok {
		return
	}

	if memberID == "" {
		h.renderLeaveReportSickForm(w, r, data, sickLeaveFormValues{
			ErrMsg:   "team member is required",
			MemberID: memberID,
			Today:    today,
		})
		return
	}

	if !h.ensureSickLeaveWritable(w, r, data, memberID, today) {
		return
	}

	leaveID, err := h.db.CreateLeaveRecord(ctx, memberID, today, today, database.LeaveTypeLeave, user.UserID)
	if err != nil {
		h.renderLeaveReportSickForm(w, r, data, sickLeaveFormValues{
			ErrMsg:   sickLeaveMessage(err),
			MemberID: memberID,
			Today:    today,
		})
		return
	}

	if err := h.maintenance.HandleLeaveChange(ctx, leaveID); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// sickLeaveMessage maps the failure of the sick-leave write onto the
// message the form shows.
//
// The raw error would put the database's own words on the page, which
// tells the reader the schema and nothing about what to do next.
func sickLeaveMessage(err error) string {
	switch {
	case errors.Is(err, database.ErrMemberNotFound):
		return "The team member is not on file."
	default:
		return "The absence could not be recorded — please try again."
	}
}

// ensureSickLeaveWritable validates a sick-leave POST body end-to-end
// (date lock → member lookup → duplicate guard) and renders the form
// with the relevant error message on any failure. Returns true when
// the request is safe to write.
//
// Extracted from handleLeaveReportSickPost so the parent stays
// under cyclop.
func (h *Handler) ensureSickLeaveWritable(w http.ResponseWriter, r *http.Request, data map[string]any, memberID, today string) bool {
	ctx := r.Context()

	// Date lock: the form's hidden inputs may be tampered with, so we
	// re-validate against the server-computed today before touching the DB.
	if err := validateSickLeaveDates(r.PostForm.Get("start_date"), r.PostForm.Get("end_date"), today); err != nil {
		h.renderLeaveReportSickForm(w, r, data, sickLeaveFormValues{
			ErrMsg: err.Error(), MemberID: memberID, Today: today,
		})
		return false
	}

	member, err := h.db.GetMemberByID(ctx, memberID)
	if err != nil || member == nil {
		h.renderLeaveReportSickForm(w, r, data, sickLeaveFormValues{
			ErrMsg: "selected team member was not found", MemberID: memberID, Today: today,
		})
		return false
	}

	// Duplicate guard: refuse to stack a second leave row for the
	// same (member, today). Without this, hitting submit twice would
	// create two parallel rows — confusing for the cover-assignment
	// engine and unhelpful for the user who isn't going to manage the
	// page to clean them up.
	dup, err := h.hasSickLeaveDuplicate(ctx, memberID, today)
	if err != nil {
		h.renderLeaveReportSickForm(w, r, data, sickLeaveFormValues{
			ErrMsg: sickLeaveMessage(err), MemberID: memberID, Today: today,
		})
		return false
	}
	if dup {
		h.renderLeaveReportSickForm(w, r, data, sickLeaveFormValues{
			ErrMsg: member.Name + " already has a leave record for today", MemberID: memberID, Today: today,
		})
		return false
	}

	return true
}

// sickLeaveFormValues is the bundle renderLeaveReportSickForm needs
// to repopulate the form on a validation failure. Pulled out as a
// struct so the call sites don't drown in positional arguments and
// so adding a new field is a single-site change.
type sickLeaveFormValues struct {
	ErrMsg   string
	MemberID string
	Today    string
}

// parseSickLeaveForm parses the sick-leave form body and captures
// the member_id value; returns ok=false on a form parse error
// (after writing a 400). Validation of member_id happens in the
// caller so the form can be re-rendered with the user's selection
// preserved.
//
// Extracted from handleLeaveReportSickPost so the parent stays
// under cyclop.
func parseSickLeaveForm(w http.ResponseWriter, r *http.Request) (memberID string, ok bool) {
	if err := r.ParseForm(); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return "", false
	}
	return strings.TrimSpace(r.PostForm.Get("member_id")), true
}

// validateSickLeaveDates accepts only start_date == end_date == today.
// The route's whole point is the same-day lock — any other shape is
// a bug or an attack.
func validateSickLeaveDates(startDate, endDate, today string) error {
	const dateLayout = "2006-01-02"

	if _, err := time.Parse(dateLayout, startDate); err != nil {
		return errors.New("start_date must be today")
	}
	if _, err := time.Parse(dateLayout, endDate); err != nil {
		return errors.New("end_date must be today")
	}
	if startDate != today {
		return errors.New("start_date must be today")
	}
	if endDate != today {
		return errors.New("end_date must be today")
	}
	return nil
}

// hasSickLeaveDuplicate reports whether a leave row already exists
// for (memberID, today). Used to refuse a second submission; the
// error from the DB lookup is propagated so genuine DB failures
// surface to the user rather than being silently treated as
// "no duplicate".
func (h *Handler) hasSickLeaveDuplicate(ctx context.Context, memberID, today string) (bool, error) {
	rows, err := h.db.GetLeaveByDate(ctx, today)
	if err != nil {
		return false, err
	}
	for i := range rows {
		if rows[i].MemberID == memberID {
			return true, nil
		}
	}
	return false, nil
}

// renderLeaveReportSickForm renders the form, optionally with an
// error message and the user's prior member selection preserved.
// The picker shows the member's display name only — emails are not
// surfaced on this page.
func (h *Handler) renderLeaveReportSickForm(w http.ResponseWriter, r *http.Request, data map[string]any, vals sickLeaveFormValues) {
	ctx := r.Context()

	members, err := h.db.GetActiveTeamMembers(ctx)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	data["Members"] = members

	if vals.ErrMsg != "" {
		data["Error"] = vals.ErrMsg
		data["SelectedMemberID"] = vals.MemberID
	}
	data["Today"] = vals.Today
	data["StartDate"] = vals.Today
	data["EndDate"] = vals.Today

	if err := h.tmpl.ExecuteTemplate(w, "leave_report_sick.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}
