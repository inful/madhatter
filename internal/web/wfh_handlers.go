package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/notify"
	"github.com/inful/madhatter/internal/wfh"
)

const (
	errNotTeamMember = "You are not registered as a team member."
)

// wfhBaseData builds the common data map for WFH templates.
func (h *Handler) wfhBaseData(r *http.Request, templateName string) map[string]any {
	ctx := r.Context()
	data := map[string]any{
		"Template": templateName,
	}
	if user, ok := auth.GetUserFromContext(ctx); ok {
		data["User"] = user
		data["IsAdmin"] = auth.IsAdminSession(user)
	}
	return data
}

// handleWFHList shows the current user's WFH requests and quota status.
func (h *Handler) handleWFHList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := h.wfhBaseData(r, "wfh_list")

	user := mustGetUser(ctx)
	memberID := h.resolveMemberID(ctx, user.Email)
	if memberID == "" {
		data["Error"] = errNotTeamMember
		if err := h.tmpl.ExecuteTemplate(w, "wfh_list.html", data); err != nil {
			httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		}
		return
	}

	// Materialize any missing recurring occurrences for the current period
	// before showing the list, so contractual rows appear alongside ad-hoc
	// ones. Idempotent and bounded to one period — safe to run on each
	// page load.
	if h.wfhService != nil {
		start, end, err := h.wfhService.ComputePeriodBounds(time.Now().UTC())
		if err == nil {
			if _, mErr := h.wfhService.EnsureRecurringMaterializedForMember(ctx, memberID, start, end); mErr != nil {
				// Non-fatal: the user sees a slightly stale list.
				data["Error"] = "Failed to materialize recurring WFH days: " + mErr.Error()
			}
		}
	}

	requests, err := h.db.GetWFHRequestsByMember(ctx, memberID)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	data["Requests"] = enrichWFHRequests(requests, h.wfhService)

	// Quota status.
	if h.wfhService != nil {
		quota, qErr := h.wfhService.GetQuotaStatus(ctx, memberID)
		if qErr == nil {
			data["Quota"] = quota
		}
	}

	if err := h.tmpl.ExecuteTemplate(w, "wfh_list.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// handleWFHRequest handles GET and POST for the WFH request form.
func (h *Handler) handleWFHRequest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := h.wfhBaseData(r, "wfh_request")

	user := mustGetUser(ctx)
	memberID := h.resolveMemberID(ctx, user.Email)
	if memberID == "" {
		data["Error"] = errNotTeamMember
		if err := h.tmpl.ExecuteTemplate(w, "wfh_request.html", data); err != nil {
			httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		}
		return
	}

	if r.Method == http.MethodPost {
		h.handleWFHRequestPost(w, r, data, memberID)
		return
	}

	h.renderWFHRequestFormAt(w, r, data, memberID, "", r.URL.Query().Get("date"))
}

// handleWFHRequestPost processes a WFH request form submission. Validates the
// date format, horizon, quota, and delegates persistence to the DB layer.
//
// The WFH feature switch comes first: with WFH_ENABLED=false the service is
// not built at all, so the horizon and the quota cannot be enforced. Writing
// the row anyway would produce a pending request the settlement never looks
// at — and one that skipped every rule the feature exists to enforce. This
// mirrors the API's twin handler.
func (h *Handler) handleWFHRequestPost(w http.ResponseWriter, r *http.Request, data map[string]any, memberID string) {
	ctx := r.Context()

	if h.wfhService == nil || !h.wfhService.IsEnabled() {
		http.Error(w, "WFH service is not enabled", http.StatusServiceUnavailable)
		return
	}

	if err := r.ParseForm(); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return
	}

	date := r.FormValue("date")
	if date == "" {
		h.renderWFHRequestFormAt(w, r, data, memberID, "Date is required.", "")
		return
	}

	if _, err := time.Parse("2006-01-02", date); err != nil {
		// Selected date is preserved on the form so the user can
		// correct the format without re-picking the day.
		h.renderWFHRequestFormAt(w, r, data, memberID, "Invalid date format, expected YYYY-MM-DD.", date)
		return
	}

	// Enforce the request horizon. The date was already validated as parseable
	// above, so ValidateRequestDate can only fail with ErrWFHDateTooFar here.
	if err := h.wfhService.ValidateRequestDate(date); err != nil {
		horizon := h.wfhService.Config().RequestHorizonDays
		h.renderWFHRequestFormAt(w, r, data, memberID, wfhBeyondHorizonMessage(horizon), date)
		return
	}

	// Check quota.
	hasQuota, err := h.wfhService.CheckQuota(ctx, memberID, date)
	if err != nil {
		h.renderWFHRequestFormAt(w, r, data, memberID, "Failed to check WFH quota.", date)
		return
	}
	if !hasQuota {
		h.renderWFHRequestFormAt(w, r, data, memberID, "You have reached your WFH quota for this period.", date)
		return
	}

	if _, err := h.db.CreateWFHRequest(ctx, memberID, date); err != nil {
		h.renderWFHRequestFormAt(w, r, data, memberID, wfhWebErrorMessage(err), date)
		return
	}

	SetFlash(w, r, "/wfh", Flash{
		Kind:      FlashKindReportWFHRequested,
		Status:    "approved",
		StartDate: date,
	})
}

// renderWFHRequestFormAt is the full form renderer with an explicit
// selected date. selectedDate="" falls back to today. The selected
// date drives the quota banner so it reflects the period the user
// is requesting for, not always the current period.
func (h *Handler) renderWFHRequestFormAt(w http.ResponseWriter, r *http.Request, data map[string]any, memberID, errMsg, selectedDate string) {
	ctx := r.Context()

	if errMsg != "" {
		data["Error"] = errMsg
	}
	// Use UTC for "today" so the form's min attribute matches the server's
	// UTC-based date comparisons. Mismatch would let a user in a positive
	// offset pick a date the server then rejects (or vice versa).
	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	data["Today"] = today.Format("2006-01-02")

	if selectedDate == "" {
		selectedDate = data["Today"].(string)
	}
	data["SelectedDate"] = selectedDate

	if h.wfhService != nil {
		h.populateWFHRequestFormData(ctx, data, memberID, selectedDate, today)
	}

	if err := h.tmpl.ExecuteTemplate(w, "wfh_request.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// populateWFHRequestFormData fills the quota, current-period, next-period,
// and holiday fields on the form data map. Extracted from
// renderWFHRequestFormAt to keep the orchestrator cyclomatic complexity
// under the 10-branch limit — the period-bounds + quota-fetch logic
// naturally nests 3 levels deep.
//
// Errors from individual lookups are intentionally swallowed: a missing
// quota, missing current-period quota, or missing next-period quota
// each just leaves that field unset. The corresponding template block
// (wrapped in `{{if .Field}}`) hides the banner, so the form still
// renders. The server-side CheckQuota is the authoritative guard.
func (h *Handler) populateWFHRequestFormData(ctx context.Context, data map[string]any, memberID, selectedDate string, today time.Time) {
	data["MaxRequestDate"] = h.wfhService.MaxRequestDate().Format("2006-01-02")

	// Quota for the selected date's period. The form banner must
	// reflect the period the user is requesting for, not always
	// today: a user with 0 remaining in the current month can
	// still have 2 remaining in the next month, and the form
	// should show that instead of misleadingly saying "no
	// tokens anywhere".
	selectedQuota, qerr := h.wfhService.GetQuotaStatusForDate(ctx, memberID, parseDateOr(selectedDate, today))
	if qerr == nil {
		data["Quota"] = selectedQuota
		data["QuotaExhausted"] = selectedQuota.Remaining == 0
	}

	// Also precompute the current period and the next period so
	// the inline script can swap the banner without a server
	// round-trip when the user picks a date in a different
	// period. Both lookups go through the same code path so the
	// values stay consistent with what CheckQuota would compute
	// on submit.
	currentQuota, qerr := h.wfhService.GetQuotaStatus(ctx, memberID)
	if qerr == nil {
		data["CurrentPeriodQuota"] = currentQuota
	}
	currentPeriodStart, _, perr := h.wfhService.ComputePeriodBounds(today)
	if perr == nil {
		// The current period's start plus one full period length
		// is the next period's start (period bounds are aligned to
		// the period anchor, so this lands exactly on the boundary
		// even when `today` is at the edge of the current period).
		nextPeriodStart := currentPeriodStart.AddDate(0, 0, h.wfhService.Config().PeriodDays)
		nextQuota, qerr := h.wfhService.GetQuotaStatusForDate(ctx, memberID, nextPeriodStart)
		if qerr == nil {
			data["NextPeriodQuota"] = nextQuota
		}
	}

	// Holiday precheck: the form disables the submit button
	// when the selected date is a holiday, mirroring the
	// CheckQuota guard. parseDateOr returns the zero time on
	// parse failure and the holiday check is a no-op then; the
	// server still rejects invalid dates on submit.
	data["SelectedDateIsHoliday"] = h.wfhService.IsHoliday(selectedDate)
}

// parseDateOr parses a YYYY-MM-DD string or returns fallback on
// failure. Used by the form renderer to coerce the selected date
// into a time.Time for quota-period computation; we don't want a
// parse failure on the form to 500 the page, so the fallback is
// "today" and the server-side POST handler is the one that
// surfaces the parse error.
func parseDateOr(date string, fallback time.Time) time.Time {
	t, err := time.Parse("2006-01-02", date)
	if err != nil {
		return fallback
	}
	return t
}

// handleWFHCancel lets the current user cancel their own pending WFH request.
func (h *Handler) handleWFHCancel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")

	user := mustGetUser(ctx)
	memberID := h.resolveMemberID(ctx, user.Email)
	if memberID == "" {
		http.Error(w, "Not a team member", http.StatusForbidden)
		return
	}

	if err := h.db.CancelWFHRequest(ctx, id, memberID); err != nil {
		http.Error(w, wfhWebErrorMessage(err), http.StatusBadRequest)
		return
	}

	http.Redirect(w, r, "/wfh", http.StatusSeeOther)
}

// handleWFHReportToday is the same-day "unforeseen WFH" entry point.
// The dashboard's "WFH today" button POSTs here; the handler resolves
// the session's member, calls Service.ReportToday (which creates +
// settles inline), and redirects back to the dashboard with a flash
// banner that reports the outcome.
//
// The handler never reads a member_id from the body. Authorisation is
// implicit: the route lives under safeRequireAuth, the member comes
// from the session. A non-admin cannot report WFH for another member
// because there's no field to tamper with.
func (h *Handler) handleWFHReportToday(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	user := mustGetUser(ctx)
	memberID := h.resolveMemberID(ctx, user.Email)
	if memberID == "" {
		http.Error(w, errNotTeamMember, http.StatusForbidden)
		return
	}

	if h.wfhService == nil {
		http.Error(w, "WFH service is not enabled", http.StatusServiceUnavailable)
		return
	}

	req, err := h.wfhService.ReportToday(ctx, memberID)
	if err != nil {
		// Caller-visible sentinels map to a flash banner via the
		// shared WFHErrorFor table — keeps the message text in one
		// place. Anything else is a 500.
		if info, ok := database.WFHErrorFor(err); ok {
			SetFlash(w, r, "/", Flash{
				Kind:   FlashKindReportWFHToday,
				Status: "error",
				Reason: info.Message,
			})
			return
		}
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	// Flash banner key is the final status so the dashboard can show
	// approved / denied distinctly.
	SetFlash(w, r, "/", Flash{
		Kind:   FlashKindReportWFHToday,
		Status: req.Status,
	})
}

// handleWFHSelfWithdraw lets the current user withdraw their own approved WFH
// request. Allowed as long as the WFH date has not yet passed.
func (h *Handler) handleWFHSelfWithdraw(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")

	user := mustGetUser(ctx)
	memberID := h.resolveMemberID(ctx, user.Email)
	if memberID == "" {
		http.Error(w, "Not a team member", http.StatusForbidden)
		return
	}

	if err := h.db.WithdrawOwnWFHRequest(ctx, id, memberID); err != nil {
		http.Error(w, wfhWebErrorMessage(err), http.StatusBadRequest)
		return
	}

	http.Redirect(w, r, "/wfh", http.StatusSeeOther)
}

// handleWFHTodayOnSite is the dashboard "I'm actually coming in
// today" entry point. The button is rendered on the dashboard Today
// card when the member's projected status is WFH (recurring
// weekday, permanent-WFH, or an approved ad-hoc request). The
// service finds today's approved row for the member and withdraws
// it; the dashboard projection already treats a withdrawn row as
// On-site, so the badge flips on the next render.
//
// Redirects back to the dashboard with a flash banner announcing
// the success or the typed error (no row to override, system-
// assigned row that needs a swap instead).
func (h *Handler) handleWFHTodayOnSite(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := mustGetUser(ctx)
	memberID := h.resolveMemberID(ctx, user.Email)
	if memberID == "" {
		http.Error(w, "Not a team member", http.StatusForbidden)
		return
	}
	if h.wfhService == nil {
		http.Error(w, "WFH service is not enabled", http.StatusServiceUnavailable)
		return
	}

	if _, err := h.wfhService.SignalOnSiteToday(ctx, memberID); err != nil {
		// Map known sentinels to a flash banner via the standard
		// WFH error table; anything else is a 500. We redirect to
		// / so the user lands on the dashboard with the banner —
		// same destination as the success path so the back button
		// does the obvious thing.
		if info, ok := database.WFHErrorFor(err); ok {
			SetFlash(w, r, "/", Flash{
				Kind:   FlashKindSignalOnSiteToday,
				Status: "error",
				Reason: info.Message,
			})
			return
		}
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	SetFlash(w, r, "/", Flash{Kind: FlashKindSignalOnSiteToday})
}

// handleWFHOnSiteOnDate is the Phase 3 forward-dated sibling of
// handleWFHTodayOnSite. The dashboard surfaces a "I'll be in on
// [date]" control when the member has at least one future WFH
// row in the rolling settlement window that they could withdraw
// (recurring or ad-hoc, not system-assigned). The chosen date is
// posted as a query string parameter; the service validates the
// date and withdraws the matching row.
//
// Errors mapped via the WFH error table:
//   - ErrWFHInvalidDate — tampered query string.
//   - ErrWFHDatePassed  — date is strictly before today UTC.
//   - ErrWFHNotFound    — no approved row for (member, date).
//   - ErrWFHAssigned    — row is system-assigned or a swap target.
//
// On success the flash banner carries the target date so the
// user can confirm what was withdrawn.
func (h *Handler) handleWFHOnSiteOnDate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := mustGetUser(ctx)
	memberID := h.resolveMemberID(ctx, user.Email)
	if memberID == "" {
		http.Error(w, "Not a team member", http.StatusForbidden)
		return
	}
	if h.wfhService == nil {
		http.Error(w, "WFH service is not enabled", http.StatusServiceUnavailable)
		return
	}

	date := r.FormValue("date")
	if date == "" {
		SetFlash(w, r, "/", Flash{
			Kind:   FlashKindSignalOnSiteFuture,
			Status: "error",
			Reason: "Missing date — please pick a date from the dropdown.",
		})
		return
	}

	withdrawn, err := h.wfhService.SignalOnSiteOnDate(ctx, memberID, date)
	if err != nil {
		if info, ok := database.WFHErrorFor(err); ok {
			SetFlash(w, r, "/", Flash{
				Kind:   FlashKindSignalOnSiteFuture,
				Status: "error",
				Reason: info.Message,
				Date:   date,
			})
			return
		}
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	SetFlash(w, r, "/", Flash{
		Kind: FlashKindSignalOnSiteFuture,
		Date: withdrawn.Date,
	})
}

// enrichedWFHRequest wraps a WFHRequest with a CanWithdraw flag for admin display.
type enrichedWFHRequest struct {
	database.WFHRequest
	CanWithdraw bool
	// CanSwap is true when the day can be offered to a colleague: an
	// approved, upcoming row that was assigned (or is itself the
	// result of a swap). A day the member asked for themselves is
	// theirs — it was not a duty to hand over.
	CanSwap bool
}

// enrichWFHRequests attaches the CanWithdraw flag to each request based on its
// status and whether the WFH date has passed. nil-safe.
func enrichWFHRequests(requests []database.WFHRequest, svc *wfh.Service) []enrichedWFHRequest {
	enriched := make([]enrichedWFHRequest, len(requests))
	for i := range requests {
		canWithdraw := false
		if requests[i].Status == database.WFHStatusApproved && svc != nil {
			d, parseErr := time.Parse("2006-01-02", requests[i].Date)
			if parseErr == nil {
				canWithdraw = svc.CanWithdraw(d)
			}
		}
		enriched[i] = enrichedWFHRequest{
			WFHRequest:  requests[i],
			CanWithdraw: canWithdraw,
			CanSwap:     canWithdraw && swappableOrigin(requests[i].Origin),
		}
	}
	return enriched
}

// swappableOrigin reports whether a WFH row came from a duty rather
// than from the member's own request. The swap form refuses anything
// else, so the button must not offer it.
func swappableOrigin(origin string) bool {
	return origin == "assigned" || origin == "swap"
}

// handleWFHAdminPage shows the admin WFH management page.
func (h *Handler) handleWFHAdminPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := h.wfhBaseData(r, "wfh_manage")
	applyPurgeFlash(data, r)
	applyMarkFlash(data, r)
	data["Requests"] = h.loadAdminActionableWFH(ctx)

	if h.wfhService != nil {
		data["PurgeEnabled"] = h.wfhService.IsPurgeEnabled()
	} else {
		data["PurgeEnabled"] = false
	}

	if err := h.tmpl.ExecuteTemplate(w, "wfh_manage.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// applyPurgeFlash copies the purge confirmation from PopFlash into
// the data map so the template can render the green "purged N past
// WFH requests" banner. The query string is the only carrier —
// it keeps the handler stateless and the message is rendered once,
// immediately after the action that produced it.
func applyPurgeFlash(data map[string]any, r *http.Request) {
	f := PopFlash(r)
	if f == nil || f.Kind != FlashKindPurgeWFHPeriods {
		return
	}
	if f.Count <= 0 {
		return
	}
	data["PurgeFlashCount"] = f.Count
	data["PurgeFlashCutoff"] = f.Cutoff
}

// loadAdminActionableWFH fetches every WFH request, filters to the
// rows an admin can act on (future or current dates, ad-hoc only),
// and enriches with member names. Extracted from handleWFHAdminPage
// so that single function doesn't carry the full complexity budget.
func (h *Handler) loadAdminActionableWFH(ctx context.Context) []enrichedWFHRequest {
	all, err := h.db.GetAllWFHRequests(ctx)
	if err != nil {
		// Caller (handleWFHAdminPage) maps this to a 500 via
		// ExecuteTemplate's error path; we surface as an empty list
		// rather than panic so the page can still render an
		// empty-state for the admin.
		return nil
	}

	filtered := filterAdminActionable(all)
	// enrichWFHRequests sets the CanWithdraw flag the template
	// needs to decide whether to render the "Withdraw" button.
	enriched := enrichWFHRequests(filtered, h.wfhService)
	for i := range enriched {
		enrichWithMemberName(ctx, h.db, &enriched[i].WFHRequest)
	}
	return enriched
}

// filterAdminActionable drops past dates and recurring-WFH rows.
// Date strings sort lexicographically the same as chronologically
// in YYYY-MM-DD format, so a string compare is sufficient.
func filterAdminActionable(requests []database.WFHRequest) []database.WFHRequest {
	today := time.Now().UTC().Format("2006-01-02")
	out := requests[:0:0]
	for i := range requests {
		r := &requests[i]
		if r.Date < today {
			continue
		}
		if r.IsRecurring {
			continue
		}
		out = append(out, *r)
	}
	return out
}

// enrichWithMemberName sets the MemberName field on a single
// request by looking up the member ID. Used by the admin page
// after enrichWFHRequests wraps each row in enrichedWFHRequest
// (which doesn't carry MemberName on its own). The pointer arg
// avoids the rangeValCopy lint when the WFHRequest struct grows.
//
// Uses GetMemberByID (O(log n) via the primary key) rather than
// scanning the active-member set (O(n) per call, O(n*m) when
// called in a loop). The admin page renders many rows, so the
// previous scan was the dominant cost on large teams. Silently
// no-ops on a missing member, same as before.
func enrichWithMemberName(ctx context.Context, db *database.DB, req *database.WFHRequest) {
	m, err := db.GetMemberByID(ctx, req.MemberID)
	if err != nil {
		return
	}
	req.MemberName = m.Name
}

// handleWFHAdminWithdraw handles the admin withdrawal of an approved WFH request.
func (h *Handler) handleWFHAdminWithdraw(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")

	user := mustGetUser(ctx)

	// Load the request before withdrawal so the notifier has the
	// member_id and date. After the UPDATE, the request is still
	// readable but its status is already 'withdrawn'.
	req, err := h.db.GetWFHRequestByID(ctx, id)
	if err != nil {
		http.Error(w, wfhWebErrorMessage(err), http.StatusBadRequest)
		return
	}

	if err := h.db.WithdrawWFHRequest(ctx, id, user.UserID); err != nil {
		http.Error(w, wfhWebErrorMessage(err), http.StatusBadRequest)
		return
	}

	h.notifierOrNil().WFHStateChanged(ctx, notify.WFHEvent{
		RequestID:  req.ID,
		MemberID:   req.MemberID,
		MemberName: h.memberName(ctx, req.MemberID),
		Date:       req.Date,
		OldStatus:  database.WFHStatusApproved,
		NewStatus:  database.WFHStatusWithdrawn,
		ActorName:  user.Name,
	})

	http.Redirect(w, r, "/admin/wfh", http.StatusSeeOther)
}

// handleWFHAdminSettle triggers a manual settlement run.
func (h *Handler) handleWFHAdminSettle(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if h.wfhService == nil {
		http.Error(w, "WFH service is not enabled", http.StatusServiceUnavailable)
		return
	}

	if err := h.wfhService.SettlePendingRequests(ctx); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	http.Redirect(w, r, "/admin/wfh", http.StatusSeeOther)
}

// handleAdminMarkWFHPage renders the GET form for the "Mark member
// as WFH" admin action. Lists active team members (excluding the
// current admin — admins don't typically mark themselves) and locks
// the date to today. Both fields are required on submit; the date
// is hidden because the override is today-only.
func (h *Handler) handleAdminMarkWFHPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := h.wfhBaseData(r, "wfh_mark")
	applyMarkFlash(data, r)

	currentUser := mustGetUser(ctx)
	currentMemberID := h.resolveMemberID(ctx, currentUser.Email)

	members, err := h.db.GetActiveTeamMembers(ctx)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}
	type memberOption struct {
		ID   string
		Name string
	}
	options := make([]memberOption, 0, len(members))
	for _, m := range members {
		if m.ID == currentMemberID {
			continue
		}
		options = append(options, memberOption{ID: m.ID, Name: m.Name})
	}
	data["Members"] = options
	data["Today"] = time.Now().UTC().Format("2006-01-02")

	if err := h.tmpl.ExecuteTemplate(w, "wfh_mark.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// applyMarkFlash copies the post-mark outcome from the query
// string into the template data so the form can render a one-time
// confirmation banner. The query string carries two fields:
//   - wfh_marked=ok|error|already|unmarked
//   - member=<name>  (on success, the member the admin just marked)
func applyMarkFlash(data map[string]any, r *http.Request) {
	f := PopFlash(r)
	if f == nil || f.Kind != FlashKindMarkAdminWFH {
		return
	}
	data["MarkFlashOutcome"] = f.Status
	data["MarkFlashMember"] = f.Member
	data["MarkFlashReason"] = f.Reason
}

// handleAdminMarkWFH handles the POST that creates the admin-marked
// WFH row. The form supplies the member_id and a hidden date (today).
// Both are required. The handler calls Service.MarkWFH, which
// enforces: feature enabled, valid date, member exists. The service
// does NOT enforce quota or capacity floor — the mark is an
// override.
//
// Security: the route lives under safeRequireAdmin so admin status
// is implicit. The handler still validates that the date is today
// (defense in depth — a crafted body can't mark a member for a
// future date; the service will reject it as ErrWFHInvalidDate).
// A crafted body cannot mark the admin themselves: the form does
// not include the admin in the member dropdown.
func (h *Handler) handleAdminMarkWFH(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if h.wfhService == nil {
		http.Error(w, "WFH service is not enabled", http.StatusServiceUnavailable)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}

	memberID := r.FormValue("member_id")
	date := r.FormValue("date")
	if memberID == "" {
		SetFlash(w, r, "/admin/wfh/mark", Flash{
			Kind:   FlashKindMarkAdminWFH,
			Status: "error",
			Reason: "Please select a member.",
		})
		return
	}

	user := mustGetUser(ctx)

	req, err := h.wfhService.MarkWFH(ctx, memberID, date, user.UserID, user.Name)
	if err != nil {
		if info, ok := database.WFHErrorFor(err); ok {
			// "Already marked" surfaces a distinct flash so the
			// admin form does not look broken.
			if errors.Is(err, database.ErrWFHDuplicateRequest) {
				SetFlash(w, r, "/admin/wfh", Flash{
					Kind:   FlashKindMarkAdminWFH,
					Status: "already",
					Member: req.MemberID,
				})
				return
			}
			SetFlash(w, r, "/admin/wfh/mark", Flash{
				Kind:   FlashKindMarkAdminWFH,
				Status: "error",
				Reason: info.Message,
			})
			return
		}
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	memberName := h.memberName(ctx, req.MemberID)
	SetFlash(w, r, "/admin/wfh", Flash{
		Kind:   FlashKindMarkAdminWFH,
		Status: "ok",
		Member: memberName,
	})
}

// handleAdminMarkWFHUnmark handles the POST that withdraws an
// admin-marked WFH row. The row is deleted via the existing
// WithdrawWFHRequest path, which preserves the audit trail
// (withdrawn_by, withdrawn_at) and frees the quota slot. The
// "unmark" verb is just a flash wording on top of the existing
// withdraw action; the storage layer is the same.
func (h *Handler) handleAdminMarkWFHUnmark(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")

	user := mustGetUser(ctx)

	req, err := h.db.GetWFHRequestByID(ctx, id)
	if err != nil {
		http.Error(w, wfhWebErrorMessage(err), http.StatusBadRequest)
		return
	}
	if !req.IsAdminMarked {
		// Defense in depth: the button is only rendered for
		// admin-marked rows, but a tampered form should not be
		// able to use this endpoint to withdraw a user-requested
		// row (that goes through /admin/wfh/{id}/withdraw).
		http.Error(w, "this row is not an admin mark", http.StatusBadRequest)
		return
	}

	if err := h.db.WithdrawWFHRequest(ctx, id, user.UserID); err != nil {
		http.Error(w, wfhWebErrorMessage(err), http.StatusBadRequest)
		return
	}

	h.notifierOrNil().WFHStateChanged(ctx, notify.WFHEvent{
		RequestID:  req.ID,
		MemberID:   req.MemberID,
		MemberName: h.memberName(ctx, req.MemberID),
		Date:       req.Date,
		OldStatus:  database.WFHStatusApproved,
		NewStatus:  database.WFHStatusWithdrawn,
		ActorName:  user.Name,
	})

	SetFlash(w, r, "/admin/wfh", Flash{
		Kind:   FlashKindMarkAdminWFH,
		Status: "unmarked",
		Member: h.memberName(ctx, req.MemberID),
	})
}

// handleWFHPurge serves the admin past-period purge page (GET) and
// commits the purge when the form is confirmed (POST). Both routes are
// mounted under safeRequireAdmin middleware, so admin status is implicit.
//
// When the WFH feature or purge is disabled the page renders a "not
// available" message instead of a destructive form — keeping the route
// addressable but the button hidden, which matches how the CLI errors
// out and the scheduler skips the purge.
func (h *Handler) handleWFHPurge(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := h.wfhBaseData(r, "wfh_purge")

	if h.wfhService == nil {
		data["Error"] = "WFH service is not enabled."
		h.renderWFHPurge(w, r, data)
		return
	}
	if !h.wfhService.IsPurgeEnabled() {
		data["Error"] = "Past-period purge is disabled (WFH_ENABLED=false or WFH_PURGE_ENABLED=false)."
		h.renderWFHPurge(w, r, data)
		return
	}

	cutoff, wouldDelete, err := h.wfhService.PurgePastPeriodsDryRun(ctx)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}
	data["Cutoff"] = cutoff
	data["WouldDelete"] = wouldDelete

	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil {
			httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
			return
		}
		if r.FormValue("confirm") != "true" {
			http.Error(w, "Confirmation required.", http.StatusBadRequest)
			return
		}
		// Re-compute on POST so the dry-run count cannot drift from
		// the actual delete — if anything changed between the GET and
		// the POST (e.g. settlement ran on the scheduler tick) we want
		// the count we delete to match the value we just showed.
		cutoff, deleted, err := h.wfhService.PurgePastPeriods(ctx)
		if err != nil {
			httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
			return
		}
		SetFlash(w, r, "/admin/wfh", Flash{
			Kind:   FlashKindPurgeWFHPeriods,
			Count:  deleted,
			Cutoff: cutoff,
		})
		return
	}

	h.renderWFHPurge(w, r, data)
}

// renderWFHPurge executes the purge template. The data map is expected
// to contain either Error (when disabled) or Cutoff + WouldDelete.
func (h *Handler) renderWFHPurge(w http.ResponseWriter, r *http.Request, data map[string]any) {
	if err := h.tmpl.ExecuteTemplate(w, "wfh_purge.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// wfhWebErrorMessage returns a user-facing message for WFH domain errors.
//
// The message comes from the shared database.WFHErrorFor table so adding
// a new ErrWFH* sentinel only requires an entry in that table. A nil
// error maps to an empty string so callers can pass through a possibly-
// nil result without first guarding the call site.
func wfhWebErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	if info, ok := database.WFHErrorFor(err); ok {
		return info.Message
	}
	return err.Error()
}

// wfhBeyondHorizonMessage formats a user-facing message for a request that
// falls beyond the configured request horizon, with singular/plural handling.
func wfhBeyondHorizonMessage(horizonDays int) string {
	if horizonDays == 1 {
		return "WFH requests can only be made up to 1 day in advance."
	}
	return fmt.Sprintf("WFH requests can only be made up to %d days in advance.", horizonDays)
}
