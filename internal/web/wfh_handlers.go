package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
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

	// The outcome of the last action on this page: a WFH request was
	// filed, and the reader is told so.
	applyOutcomeFlash(r, data)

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
				// The cause goes to the log; the page carries a
				// fixed message, because the raw error would put
				// the database's own words on the screen
				// ("database is locked (5) (SQLITE_BUSY)").
				slog.ErrorContext(ctx, "failed to materialize recurring WFH days",
					"member", memberID, "error", mErr)
				data["Error"] = "Some recurring WFH days could not be prepared — the list may be incomplete."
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
		h.renderWFHRequestFormAt(w, r, data, memberID, wfhQuotaErrorMessage(err), date)
		return
	}
	if !hasQuota {
		h.renderWFHRequestFormAt(w, r, data, memberID, "You have reached your WFH quota for this period.", date)
		return
	}

	if _, err := h.db.CreateWFHRequest(ctx, memberID, date); err != nil {
		// The page shows a message the reader can act on; the log
		// keeps the cause, so the operator still sees what happened.
		slog.ErrorContext(ctx, "WFH request failed", "member", memberID, "date", date, "error", err)
		h.renderWFHRequestFormAt(w, r, data, memberID, wfhWebErrorMessage(err), date)
		return
	}

	SetFlash(w, r, "/wfh", Flash{
		Kind:      FlashKindReportWFHRequested,
		Status:    "approved",
		StartDate: date,
		Reason:    "WFH request submitted for " + date + ".",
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
		slog.ErrorContext(ctx, "WFH cancel failed", "id", id, "error", err)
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
		slog.ErrorContext(ctx, "WFH withdraw failed", "id", id, "error", err)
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

	if !h.requireAdminSession(w, r) {
		return
	}

	data := h.wfhBaseData(r, "wfh_manage")

	// The outcome of the last action on this page: a day was
	// reassigned, or the request to reassign one was refused.
	applyOutcomeFlash(r, data)
	applyPurgeFlash(data, r)
	// One member load for the page: the names on the rows and the
	// drop-down both come from it. The rows used to ask the database
	// for each member one at a time — a page of twenty rows was
	// twenty queries — and the drop-down asked again.
	members, err := h.db.GetAllTeamMembers(ctx)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}
	data["Requests"] = h.loadAdminWFHWindow(ctx, members)
	data["Members"] = wfhMemberOptions(activeMembers(members))
	data["Today"] = time.Now().UTC().Format("2006-01-02")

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

// adminWFHWindowDays is how far the admin list reaches in each
// direction: the last 90 days and the next 90. A dead row left behind
// by an older version sits inside that window, and the read stays
// bounded instead of "every row ever".
const adminWFHWindowDays = 90

// loadAdminWFHWindow fetches the WFH rows in the admin window and
// enriches them with the member names. Extracted from
// handleWFHAdminPage so that single function doesn't carry the full
// complexity budget.
func (h *Handler) loadAdminWFHWindow(ctx context.Context, members []database.TeamMember) []enrichedWFHRequest {
	today := time.Now().UTC()
	start := today.AddDate(0, 0, -adminWFHWindowDays).Format("2006-01-02")
	end := today.AddDate(0, 0, adminWFHWindowDays).Format("2006-01-02")

	rows, err := h.db.GetWFHRequestsByDateRange(ctx, start, end)
	if err != nil {
		// Surface as an empty list rather than panic so the page can
		// still render an empty-state for the admin.
		return nil
	}

	names := memberNameMap(members)
	enriched := enrichWFHRequests(filterAdminWindow(rows, members), h.wfhService)
	for i := range enriched {
		enriched[i].MemberName = names[enriched[i].MemberID]
	}
	return enriched
}

// memberNameMap indexes the members by id, so a page that names them
// looks them up once.
func memberNameMap(members []database.TeamMember) map[string]string {
	names := make(map[string]string, len(members))
	for _, m := range members {
		names[m.ID] = m.Name
	}
	return names
}

// filterAdminWindow drops the healthy recurring rows: the member's
// contractual days, which the team page owns. Every other row in the
// window is shown whatever its state — the dead rows (withdrawn,
// denied, pending) are exactly what the admin needs to find.
//
// A recurring row whose day the member is NO LONGER contracted for is
// shown too: it is the row that keeps them off the rota, and the
// admin has to be able to see it to clear it.
func filterAdminWindow(requests []database.WFHRequest, members []database.TeamMember) []database.WFHRequest {
	byID := make(map[string]database.TeamMember, len(members))
	for i := range members {
		byID[members[i].ID] = members[i]
	}
	out := requests[:0:0]
	for i := range requests {
		r := &requests[i]
		if r.IsRecurring && r.Status == database.WFHStatusApproved && stillContractual(r, byID) {
			continue
		}
		out = append(out, *r)
	}
	return out
}

// stillContractual reports whether the row's day is still one of the
// member's contractual WFH days.
func stillContractual(r *database.WFHRequest, members map[string]database.TeamMember) bool {
	member, known := members[r.MemberID]
	if !known {
		return false
	}
	date, err := time.Parse("2006-01-02", r.Date)
	if err != nil {
		return false
	}
	switch date.Weekday() {
	case time.Monday:
		return member.RecurringWFHMonday
	case time.Tuesday:
		return member.RecurringWFHTuesday
	case time.Wednesday:
		return member.RecurringWFHWednesday
	case time.Thursday:
		return member.RecurringWFHThursday
	case time.Friday:
		return member.RecurringWFHFriday
	case time.Saturday, time.Sunday:
		// The weekend is never a contractual WFH day.
	}
	return false
}

// handleWFHAdminSettle triggers a manual settlement run.
func (h *Handler) handleWFHAdminSettle(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdminSession(w, r) {
		return
	}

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

// wfhMemberOption is one entry of the set form's member dropdown.
type wfhMemberOption struct {
	ID   string
	Name string
}

// wfhMemberOptions lists the members the set form offers. A member
// who has left is not in the list, but their dead rows stay
// reachable through the per-row clear action.
func wfhMemberOptions(members []database.TeamMember) []wfhMemberOption {
	options := make([]wfhMemberOption, 0, len(members))
	for _, m := range members {
		options = append(options, wfhMemberOption{ID: m.ID, Name: m.Name})
	}
	return options
}

// The admin WFH page's outcome banner comes from the generic reader
// (applyOutcomeFlash): the mark flash carries a message and a status,
// and the generic banner renders it -- one reader, one banner, so the
// page never shows the same outcome twice. Only the purge keeps a
// reader of its own: its outcome is a count and a cutoff rather than
// a message.

// handleAdminWFHSet sets a member's WFH for a day or for a range of
// days. The form carries member_id, date_from and an optional
// date_to: an empty date_to means a single day, and date_from
// defaults to today.
//
// The set is an override: the quota and the on-site floor do not
// refuse it. The day still counts afterwards, so the dashboard math
// stays honest.
//
// Security: the route lives under safeRequireAdmin, and the handler
// checks the session itself before it looks at the body — a missing
// session is a 401 and a signed-in non-admin is a 403. A crafted
// member_id is refused by the service, which checks that the member
// exists before it writes.
func (h *Handler) handleAdminWFHSet(w http.ResponseWriter, r *http.Request) {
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
	if h.wfhService == nil {
		http.Error(w, "WFH service is not enabled", http.StatusServiceUnavailable)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}

	memberID := r.FormValue("member_id")
	if memberID == "" {
		h.setAdminWFHFlash(w, r, "error", "Please select a member.")
		return
	}

	from := r.FormValue("date_from")
	if from == "" {
		from = time.Now().UTC().Format("2006-01-02")
	}
	to := r.FormValue("date_to")

	if to == "" {
		h.setAdminWFHForDate(w, r, memberID, from, user)
		return
	}
	h.setAdminWFHForRange(w, r, memberID, from, to, user)
}

// setAdminWFHForDate sets a single day and flashes the outcome.
func (h *Handler) setAdminWFHForDate(w http.ResponseWriter, r *http.Request, memberID, date string, user *sqlc.GetSessionByTokenRow) {
	ctx := r.Context()

	req, err := h.wfhService.SetWFHForDate(ctx, memberID, date, user.UserID, user.Name)
	if err != nil {
		h.setAdminWFHError(w, r, err)
		return
	}
	name := h.memberName(ctx, req.MemberID)
	h.setAdminWFHFlash(w, r, "ok", fmt.Sprintf("WFH set for %s on %s.", name, req.Date))
}

// maxListedSkippedDays caps how many skipped dates the flash message
// names: a long range would otherwise put a date per day into the
// flash URL.
const maxListedSkippedDays = 10

// setAdminWFHForRange sets every working day in the range and flashes
// what the range actually covered: the days it set and the days it
// skipped.
func (h *Handler) setAdminWFHForRange(w http.ResponseWriter, r *http.Request, memberID, from, to string, user *sqlc.GetSessionByTokenRow) {
	ctx := r.Context()

	set, err := h.wfhService.SetWFHForRange(ctx, memberID, from, to, user.UserID, user.Name)
	if err != nil {
		h.setAdminWFHError(w, r, err)
		return
	}
	name := h.memberName(ctx, memberID)
	message := fmt.Sprintf("WFH set for %s on %d day(s): %s.", name, len(set), strings.Join(set, ", "))
	if skipped := adminWFHRangeSkipped(from, to, set); len(skipped) > 0 {
		listed := skipped
		more := ""
		if len(listed) > maxListedSkippedDays {
			more = fmt.Sprintf(" and %d more", len(listed)-maxListedSkippedDays)
			listed = listed[:maxListedSkippedDays]
		}
		message += " Skipped: " + strings.Join(listed, ", ") + more + "."
	}
	h.setAdminWFHFlash(w, r, "ok", message)
}

// handleAdminWFHClear clears a member's WFH on a date. The form
// carries member_id and date. The row is withdrawn whatever state it
// is in, so a dead row (withdrawn, denied, pending) and a
// picker-assigned one are all reachable: the admin is correcting the
// record, and the ordinary withdraw refuses those.
func (h *Handler) handleAdminWFHClear(w http.ResponseWriter, r *http.Request) {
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
	if memberID == "" || date == "" {
		h.setAdminWFHFlash(w, r, "error", "A member and a date are required.")
		return
	}

	if _, err := h.wfhService.ClearWFHForDate(ctx, memberID, date, user.UserID, user.Name); err != nil {
		h.setAdminWFHError(w, r, err)
		return
	}
	name := h.memberName(ctx, memberID)
	h.setAdminWFHFlash(w, r, "cleared",
		fmt.Sprintf("WFH cleared for %s on %s. The quota slot is free.", name, date))
}

// setAdminWFHError flashes the outcome of a failed admin WFH action.
// A duplicate is its own outcome: the day is already set, and the
// admin gets to know that rather than a generic error. Anything the
// WFH error table does not know is a 500.
func (h *Handler) setAdminWFHError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, database.ErrWFHDuplicateRequest) {
		h.setAdminWFHFlash(w, r, "already", "That member already has WFH on that date.")
		return
	}
	if info, ok := database.WFHErrorFor(err); ok {
		h.setAdminWFHFlash(w, r, "error", info.Message)
		return
	}
	httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
}

// setAdminWFHFlash flashes the outcome of an admin WFH action. The
// message rides the flash, so the admin lands back on the list with a
// one-time banner instead of a page they have to read twice.
func (h *Handler) setAdminWFHFlash(w http.ResponseWriter, r *http.Request, status, message string) {
	SetFlash(w, r, "/admin/wfh", Flash{
		Kind:   FlashKindMarkAdminWFH,
		Status: status,
		Reason: message,
	})
}

// adminWFHRangeSkipped lists the dates in the range that the set did
// not touch: the weekends, the holidays and the days that were
// already WFH. The admin asked for a span, so they get to see what
// the span actually covered.
func adminWFHRangeSkipped(from, to string, set []string) []string {
	fromTime, err := time.Parse("2006-01-02", from)
	if err != nil {
		return nil
	}
	toTime, err := time.Parse("2006-01-02", to)
	if err != nil {
		return nil
	}

	skipped := []string{}
	for d := fromTime; !d.After(toTime); d = d.AddDate(0, 0, 1) {
		date := d.Format("2006-01-02")
		if !slices.Contains(set, date) {
			skipped = append(skipped, date)
		}
	}
	return skipped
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
	if !h.requireAdminSession(w, r) {
		return
	}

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

// wfhQuotaErrorMessage returns the message for a failed quota check.
//
// The shared database.WFHErrorFor table carries the wording for the
// sentinels a quota check can hit -- a holiday above all -- so the
// reader is told what to do instead of reading a bare failure. A
// failure the table does not know keeps the quota wording, which
// names the step that failed.
func wfhQuotaErrorMessage(err error) string {
	if info, ok := database.WFHErrorFor(err); ok {
		return info.Message
	}
	return "Failed to check WFH quota."
}

// wfhWebErrorMessage returns a user-facing message for WFH domain errors.
//
// The message comes from the shared database.WFHErrorFor table so adding
// a new ErrWFH* sentinel only requires an entry in that table. A nil
// error maps to an empty string so callers can pass through a possibly-
// nil result without first guarding the call site.
//
// An error the table does not know gets a fixed message. The raw error
// would put the database's own words on the page -- "database is locked
// (5) (SQLITE_BUSY)" -- which tells the reader nothing about what to do
// next. The operator still sees the detail: the caller logs it.
func wfhWebErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	if info, ok := database.WFHErrorFor(err); ok {
		return info.Message
	}
	return "The request could not be completed — please try again."
}

// wfhBeyondHorizonMessage formats a user-facing message for a request that
// falls beyond the configured request horizon, with singular/plural handling.
func wfhBeyondHorizonMessage(horizonDays int) string {
	if horizonDays == 1 {
		return "WFH requests can only be made up to 1 day in advance."
	}
	return fmt.Sprintf("WFH requests can only be made up to %d days in advance.", horizonDays)
}
