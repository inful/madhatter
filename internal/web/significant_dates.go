package web

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/significantdates"
)

// significantDateFormValues is the parsed admin form body.
type significantDateFormValues struct {
	Title       string
	Description string
	Date        string
	Recurrence  string
	// LeadDays is nil when the form left the field empty: the item
	// then uses the global default.
	LeadDays *int
}

// toModel turns the parsed form into the model the service stores.
func (v significantDateFormValues) toModel() significantdates.SignificantDate {
	return significantdates.SignificantDate{
		Title:       v.Title,
		Description: v.Description,
		Date:        v.Date,
		Recurrence:  v.Recurrence,
		LeadDays:    v.LeadDays,
	}
}

// loadSignificantDates fills the data map with the significant dates
// that are due soon: the block the dashboard, the leave-proposal form
// and the leave requests list share.
//
// A nil service means there are none — the block renders nothing, the
// way a nil WFH service means no WFH.
func (h *Handler) loadSignificantDates(ctx context.Context, data map[string]any) {
	if h.significantDates == nil {
		return
	}
	occurrences, err := h.significantDates.Visible(ctx, time.Now().UTC())
	if err != nil {
		// The block is a convenience, not a load-bearing part of the
		// page: a failed probe leaves it out rather than failing the
		// page.
		slog.WarnContext(ctx, "significant dates probe failed", "error", err)
		return
	}
	data["SignificantDates"] = occurrences
}

// handleSignificantDatesPage renders the admin page: every
// significant date, including the ones whose date has passed — those
// must stay findable and editable.
func (h *Handler) handleSignificantDatesPage(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireSignificantDatesAdmin(w, r)
	if !ok {
		return
	}
	if h.significantDates == nil {
		http.Error(w, "significant dates are not available", http.StatusServiceUnavailable)
		return
	}

	items, err := h.significantDates.List(r.Context())
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	// AheadDays is the default lead time the items without their own
	// use. The service was built with the same value (the handler is
	// wired in internal/api/web_routes.go), so the page and the
	// service agree.
	data := map[string]any{
		"Template":            "significant_dates",
		"User":                user,
		"IsAdmin":             true,
		"AheadDays":           significantdates.LoadConfigFromEnv(),
		"AllSignificantDates": items,
	}
	if err := h.tmpl.ExecuteTemplate(w, "significant_dates.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// handleSignificantDatesCreate stores a new significant date.
//
// The creator is the session's user id, never the form: the form
// body carries no creator field at all.
func (h *Handler) handleSignificantDatesCreate(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireSignificantDatesAdmin(w, r)
	if !ok {
		return
	}
	if h.significantDates == nil {
		http.Error(w, "significant dates are not available", http.StatusServiceUnavailable)
		return
	}

	values, ok := parseSignificantDateForm(w, r)
	if !ok {
		return
	}

	if _, err := h.significantDates.Create(r.Context(), values.toModel(), user.UserID); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	http.Redirect(w, r, "/admin/dates", http.StatusSeeOther)
}

// handleSignificantDatesUpdate rewrites a stored significant date.
func (h *Handler) handleSignificantDatesUpdate(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireSignificantDatesAdmin(w, r)
	if !ok {
		return
	}
	if h.significantDates == nil {
		http.Error(w, "significant dates are not available", http.StatusServiceUnavailable)
		return
	}

	id := chi.URLParam(r, "id")
	if id == "" {
		http.Error(w, "id cannot be empty", http.StatusBadRequest)
		return
	}

	values, ok := parseSignificantDateForm(w, r)
	if !ok {
		return
	}

	model := values.toModel()
	model.ID = id
	if err := h.significantDates.Update(r.Context(), model, user.UserID); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	http.Redirect(w, r, "/admin/dates", http.StatusSeeOther)
}

// handleSignificantDatesDelete removes a significant date.
func (h *Handler) handleSignificantDatesDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireSignificantDatesAdmin(w, r); !ok {
		return
	}
	if h.significantDates == nil {
		http.Error(w, "significant dates are not available", http.StatusServiceUnavailable)
		return
	}

	id := chi.URLParam(r, "id")
	if id == "" {
		http.Error(w, "id cannot be empty", http.StatusBadRequest)
		return
	}

	if err := h.significantDates.Delete(r.Context(), id); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	http.Redirect(w, r, "/admin/dates", http.StatusSeeOther)
}

// requireSignificantDatesAdmin checks the session and the admin flag
// itself, in the pattern of the leave handlers.
//
// A missing session is a hard 401: the safeRequireAuth middleware
// guarantees a user in production, and the handler's strict check is
// defense in depth against a middleware bypass. A signed-in
// non-admin is a 403.
//
// The check runs before the form body is parsed, so a crafted request
// never reaches the parser on behalf of somebody who may not write.
func (h *Handler) requireSignificantDatesAdmin(w http.ResponseWriter, r *http.Request) (*sqlc.GetSessionByTokenRow, bool) {
	user, ok := auth.GetUserFromContext(r.Context())
	if !ok || user == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return nil, false
	}
	if !auth.IsAdminSession(user) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return nil, false
	}
	return user, true
}

// parseSignificantDateForm parses the admin form body and validates
// it. A bad value is a 400: an empty title, a malformed date, a
// negative lead time, an unknown recurrence. The database's CHECK
// constraints are the last line, not the first.
//
// On a bad value it writes the response and returns ok=false, so the
// caller can just return.
func parseSignificantDateForm(w http.ResponseWriter, r *http.Request) (significantDateFormValues, bool) {
	if err := r.ParseForm(); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return significantDateFormValues{}, false
	}

	values := significantDateFormValues{
		Title:       strings.TrimSpace(r.PostForm.Get("title")),
		Description: strings.TrimSpace(r.PostForm.Get("description")),
		Date:        strings.TrimSpace(r.PostForm.Get("date")),
		Recurrence:  strings.TrimSpace(r.PostForm.Get("recurrence")),
	}

	if values.Title == "" {
		http.Error(w, "title cannot be empty", http.StatusBadRequest)
		return significantDateFormValues{}, false
	}
	if _, err := time.Parse("2006-01-02", values.Date); err != nil {
		http.Error(w, "date must be YYYY-MM-DD", http.StatusBadRequest)
		return significantDateFormValues{}, false
	}
	switch values.Recurrence {
	case significantdates.RecurrenceNone, significantdates.RecurrenceYearly:
	default:
		http.Error(w, "unknown recurrence", http.StatusBadRequest)
		return significantDateFormValues{}, false
	}

	if raw := strings.TrimSpace(r.PostForm.Get("lead_days")); raw != "" {
		lead, err := strconv.Atoi(raw)
		if err != nil || lead < 0 {
			http.Error(w, "lead_days must be a number of days", http.StatusBadRequest)
			return significantDateFormValues{}, false
		}
		values.LeadDays = &lead
	}

	return values, true
}
