package web

import (
	"context"
	"net/http"
	"time"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/rota"
)

func (h *Handler) handleScheduleGenerate(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdminSession(w, r) {
		return
	}

	if r.Method == http.MethodPost {
		h.handleScheduleGeneratePost(w, r)
		return
	}

	// GET request - show form.
	h.handleScheduleGenerateGet(w, r)
}

func (h *Handler) handleScheduleGeneratePost(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return
	}

	// Validate team members.
	if !h.validateTeamMembers(ctx, w, r) {
		return
	}

	// Parse and validate dates.
	start, end, ok := h.parseDateRange(w, r)
	if !ok {
		return
	}

	// Generate schedule based on mode.
	regenerate := r.FormValue("regenerate") == "on"
	var err error
	if regenerate {
		_, err = h.maintenance.RegenerateSchedule(ctx, start, end)
	} else {
		_, err = h.maintenance.GenerateMissingDays(ctx, start, end)
	}

	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	// Count the working days the user asked to generate, for the
	// success banner. The maintenance call doesn't return this count;
	// we compute it from the start/end dates and the same rule the
	// generator uses: the weekdays, minus the public holidays the
	// generator skips. A count that included the holidays overstated
	// what was written — "Schedule generated (23 weekdays)" for a
	// January with a public holiday in it, and the rota carried 22.
	days := h.inclusiveWorkingDayCount(start, end)
	SetFlash(w, r, "/", Flash{
		Kind:  FlashKindReportScheduleGenerated,
		Count: int64(days),
	})
}

// inclusiveWorkingDayCount returns the number of working days
// (Mon–Fri, minus the public holidays) in the inclusive range
// [from, to]. The generator uses the same rule, so the success
// banner's count matches what it wrote.
func (h *Handler) inclusiveWorkingDayCount(from, to time.Time) int {
	if to.Before(from) {
		return 0
	}
	count := 0
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		if h.isNonBusinessDay(d) {
			continue
		}
		count++
	}
	return count
}

func (h *Handler) handleScheduleGenerateGet(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !h.validateTeamMembers(ctx, w, r) {
		return
	}

	data := map[string]any{
		"Template": "schedule_generate",
	}

	// Add user info to data.
	if user, ok := auth.GetUserFromContext(ctx); ok {
		data["User"] = user
		data["IsAdmin"] = auth.IsAdminSession(user)
	}

	// UTC: the app's day is the UTC day, and the generator works in
	// UTC.
	now := time.Now().UTC()
	data["DefaultStart"] = now.Format("2006-01-02")
	data["DefaultEnd"] = now.AddDate(0, 1, 0).Format("2006-01-02")

	if err := h.tmpl.ExecuteTemplate(w, "schedule_generate.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

func (h *Handler) validateTeamMembers(ctx context.Context, w http.ResponseWriter, r *http.Request) bool {
	members, err := h.db.GetActiveTeamMembers(ctx)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return false
	}
	if len(members) == 0 {
		http.Error(w, "No team members found. Please add team members first.", http.StatusBadRequest)
		return false
	}
	return true
}

func (h *Handler) parseDateRange(w http.ResponseWriter, r *http.Request) (time.Time, time.Time, bool) {
	startDate := r.FormValue("start_date")
	endDate := r.FormValue("end_date")

	start, err := time.Parse("2006-01-02", startDate)
	if err != nil {
		http.Error(w, "Invalid start date format", http.StatusBadRequest)
		return time.Time{}, time.Time{}, false
	}

	end, err := time.Parse("2006-01-02", endDate)
	if err != nil {
		http.Error(w, "Invalid end date format", http.StatusBadRequest)
		return time.Time{}, time.Time{}, false
	}

	if end.Before(start) {
		http.Error(w, "The end date must not be before the start date", http.StatusBadRequest)
		return time.Time{}, time.Time{}, false
	}
	if end.Sub(start) > rota.MaxScheduleRangeDays*24*time.Hour {
		http.Error(w, "The range is too long — at most a year", http.StatusBadRequest)
		return time.Time{}, time.Time{}, false
	}

	return start, end, true
}
