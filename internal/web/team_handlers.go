package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
)

const maxTeamFormBytes = 1 << 20

type teamUserView struct {
	ID          string
	Name        string
	Email       string
	IsAdmin     bool
	IsActive    bool
	Deactivated bool
	CreatedAt   string
}

func (h *Handler) handleTeamPost(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Defense in depth: even though the route is mounted in the
	// admin-only subtree behind safeRequireAuth, the AGENTS.md
	// security contract requires every handler that mutates
	// per-user data to refuse with 401 when the session is
	// missing — so a future route move can't regress the
	// check. A nil/empty user context means the middleware was
	// bypassed.
	user, ok := auth.GetUserFromContext(ctx)
	if !ok || user == nil {
		httpError(w, r, http.StatusUnauthorized, "Authentication required.", nil)
		return
	}
	if !auth.IsAdminSession(user) {
		httpError(w, r, http.StatusForbidden, "Admin access required.", nil)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxTeamFormBytes)
	if err := r.ParseForm(); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return
	}

	name := strings.TrimSpace(r.PostForm.Get("name"))
	email := strings.TrimSpace(r.PostForm.Get("email"))
	birthdate, birthErr := parseOptionalBirthdate(r.PostForm.Get("birthdate"))
	if birthErr != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid birthdate.", birthErr)
		return
	}

	// Validate at handler level so an admin typing an env-var
	// name (or any other non-address) into the email field gets
	// immediate feedback, not a 30-minute outbox retry loop.
	if err := validateTeamMemberInput(name, email); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return
	}

	_, err := h.db.AddTeamMember(ctx, name, email, birthdate)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	if err := h.maintenance.HandleTeamChange(ctx); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	SetFlash(w, r, "/team", Flash{Kind: FlashKindReportMemberAdded})
}

//nolint:cyclop // Team page handler orchestrates reads/sync/render branches.
func (h *Handler) handleTeam(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := map[string]any{
		"Template": "team",
	}

	// Tabs: query-param driven. The default ("all") renders both
	// the Rota Members and Login Accounts sections. ?tab=rota
	// collapses to the rota side; ?tab=accounts collapses to the
	// accounts side. The value is whitelisted so a typo'd query
	// param falls back to "all" rather than rendering a broken
	// template. The base template reads .Tab and adds a body
	// class (tab-rota, tab-accounts, or tab-all) so CSS can hide
	// the inactive sections without per-section {{if}} wrapping.
	switch r.URL.Query().Get("tab") {
	case "rota", "accounts", "all":
		data["Tab"] = r.URL.Query().Get("tab")
	default:
		data["Tab"] = "all"
	}

	if user, ok := auth.GetUserFromContext(ctx); ok {
		data["User"] = user
		data["IsAdmin"] = auth.IsAdminSession(user)
	}

	// The name filter. The rota list is a wall of forms, so finding
	// one person meant scrolling the page.
	nameFilter := strings.TrimSpace(r.URL.Query().Get("name"))

	if r.Method == http.MethodPost {
		h.handleTeamPost(w, r)
		return
	}

	members, err := h.db.GetActiveTeamMembers(ctx)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	if h.development {
		if syncErr := h.syncDevelopmentUsersWithTeamMembers(ctx, members); syncErr != nil {
			http.Error(w, syncErr.Error(), http.StatusInternalServerError)
			return
		}
	}

	users, err := h.db.GetQueries().ListActiveUsers(ctx)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}
	adminCount, err := h.db.GetQueries().CountAdmins(ctx)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}
	pendingUsers, err := h.db.GetQueries().ListPendingUsers(ctx)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}
	deactivatedUsers, err := h.db.GetQueries().ListDeactivatedUsers(ctx)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	data["Members"] = filterTeamMembers(members, nameFilter)
	data["Users"] = filterUserViews(buildUserViews(users), nameFilter)
	data["PendingUsers"] = buildUserViews(pendingUsers)
	data["DeactivatedUsers"] = buildUserViews(deactivatedUsers)
	data["AdminCount"] = adminCount
	data["PendingCount"] = len(pendingUsers)
	data["NameFilter"] = nameFilter

	// Build subscription activity map: member ID → {RotaActive, MeetingsActive}.
	// A subscription is "active" if it was used in the last 7 days.
	const activeSubscriptionDays = 7
	since := time.Now().AddDate(0, 0, -activeSubscriptionDays)
	activity, err := h.db.GetSubscriptionActivityByMember(ctx, since)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	data["SubscriptionActivity"] = activity

	if err := h.tmpl.ExecuteTemplate(w, "team.html", data); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

// matchesNameFilter reports whether a name or an email contains the
// filter text, case-insensitively.
func matchesNameFilter(name, email, filter string) bool {
	f := strings.ToLower(filter)
	return strings.Contains(strings.ToLower(name), f) ||
		strings.Contains(strings.ToLower(email), f)
}

// filterTeamMembers keeps the members whose name or email contains
// the filter text. An empty filter keeps them all.
func filterTeamMembers(members []database.TeamMember, filter string) []database.TeamMember {
	if filter == "" {
		return members
	}
	out := make([]database.TeamMember, 0, len(members))
	for i := range members {
		if matchesNameFilter(members[i].Name, members[i].Email, filter) {
			out = append(out, members[i])
		}
	}
	return out
}

// filterUserViews is the login-accounts counterpart of
// filterTeamMembers.
func filterUserViews(views []teamUserView, filter string) []teamUserView {
	if filter == "" {
		return views
	}
	out := make([]teamUserView, 0, len(views))
	for i := range views {
		if matchesNameFilter(views[i].Name, views[i].Email, filter) {
			out = append(out, views[i])
		}
	}
	return out
}

// buildUserViews converts a slice of sqlc.User rows into the
// template-facing view struct. The "IsActive" and "Deactivated"
// flags are derived from the row's is_active and deactivated_at
// columns. "CreatedAt" is a render-ready timestamp so the
// template can show "signed in 3 days ago" without doing the
// formatting itself.
func buildUserViews(rows []sqlc.User) []teamUserView {
	views := make([]teamUserView, 0, len(rows))
	for i := range rows {
		u := rows[i]
		views = append(views, teamUserView{
			ID:          u.ID,
			Name:        u.Name,
			Email:       u.Email,
			IsAdmin:     auth.IsAdmin(u.IsAdmin),
			IsActive:    u.IsActive.Valid && u.IsActive.Int64 == 1,
			Deactivated: u.DeactivatedAt.Valid,
			CreatedAt:   formatUserCreatedAt(u.CreatedAt),
		})
	}
	return views
}

// formatUserCreatedAt renders a user.CreatedAt timestamp for the
// template, returning "" if the value is absent. The format is
// "2006-01-02 15:04 UTC" — enough granularity for the team page
// to show "signed in N days ago".
func formatUserCreatedAt(t sql.NullTime) string {
	if !t.Valid {
		return ""
	}
	return t.Time.UTC().Format("2006-01-02 15:04 MST")
}

func (h *Handler) syncDevelopmentUsersWithTeamMembers(ctx context.Context, members []database.TeamMember) error {
	for _, member := range members {
		_, err := h.db.GetQueries().GetUserByEmail(ctx, member.Email)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		_, createErr := h.db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
			ID:         uuid.New().String(),
			Email:      member.Email,
			Name:       member.Name,
			Provider:   "fake",
			ProviderID: member.Email,
		})
		if createErr != nil {
			return createErr
		}
	}

	return nil
}

// validateTeamMemberInput validates name and email inputs.
func validateTeamMemberInput(name, email string) error {
	if name == "" {
		return errors.New("name cannot be empty")
	}
	if email == "" {
		return errors.New("email cannot be empty")
	}
	if len(name) > maxStringLength {
		return errors.New("name is too long (max 255 characters)")
	}
	if len(email) > maxStringLength {
		return errors.New("email is too long (max 255 characters)")
	}
	// Validate email format.
	if _, err := mail.ParseAddress(email); err != nil {
		return errors.New("invalid email format")
	}
	// Security review finding #7: reject C0/C1 control characters
	// in the name and the email local-part. A CRLF or NUL byte
	// in either field would let a malicious admin inject
	// structure into the ICS calendar feed (the ical.go path
	// concatenates memberName into event.SUMMARY via
	// fmt.Sprintf, and the library's line-folding/escape logic
	// is not a substitute for input validation). The form layer
	// is the right place to reject — the ICS generator is then
	// free to assume the input is structurally clean.
	if err := rejectControlCharacters("name", name); err != nil {
		return err
	}
	if err := rejectControlCharacters("email", email); err != nil {
		return err
	}
	return nil
}

// rejectControlCharacters returns an error if value contains
// any C0 (0x00-0x1F) or C1 (0x80-0x9F) control code point.
// Whitespace ASCII chars like space and tab are themselves C0
// (0x09, 0x20) — we treat space as legitimate and only reject
// the 30 control characters that are syntactically meaningless
// in human names. Tab and newline are also rejected: tabs
// don't belong in display names, and newlines are the
// CRLF-injection vector.
func rejectControlCharacters(field, value string) error {
	for _, r := range value {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			return fmt.Errorf("%s contains a disallowed control character (tab/newline/CR)", field)
		case r < 0x20: //nolint:mnd // explicit literal makes the C0 boundary obvious
			return fmt.Errorf("%s contains a disallowed control character (0x%02X)", field, r)
		case r >= 0x7F && r <= 0x9F:
			return fmt.Errorf("%s contains a disallowed C1 control character (U+%04X)", field, r)
		}
	}
	return nil
}

// parseOptionalBirthdate parses the optional `birthdate` form
// field for #60. Returns:
//   - (nil, nil) when the field is empty (admin didn't enter one
//     or admin explicitly cleared it via the edit form).
//   - (*time.Time, nil) when the field parses as "YYYY-MM-DD".
//   - (nil, err) when the field is present but malformed or out
//     of range (rejected by the caller with a 400).
//
// Future-dated birthdates are rejected because they have no
// celebratory meaning. Pre-1900 birthdates are also rejected
// as a sanity check — admin likely mistyped a year.
func parseOptionalBirthdate(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil //nolint:nilnil // empty input is a valid "no birthdate" signal.
	}
	t, err := time.ParseInLocation("2006-01-02", raw, time.UTC)
	if err != nil {
		return nil, fmt.Errorf("birthdate must be in YYYY-MM-DD form: %w", err)
	}
	today := time.Now().UTC().Truncate(24 * time.Hour) //nolint:mnd // 24h = 1 day; constant mirrors time.Hour convention.
	if t.After(today) {
		return nil, errors.New("birthdate cannot be in the future")
	}
	// pre-1900 dates are almost certainly typos; sanity check.
	if t.Year() < 1900 { //nolint:mnd // year-of-birth sanity floor; not a derived value.
		return nil, errors.New("birthdate year must be 1900 or later")
	}
	return &t, nil
}

func (h *Handler) handleTeamMemberEdit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	memberID := chi.URLParam(r, "id")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Defense in depth — see handleTeamPost. The route is
	// mounted behind safeRequireAuth + RequireAdmin in
	// routes.go, but the AGENTS.md security contract requires
	// the handler to refuse when the session is missing so a
	// future route-move can't regress the check.
	user, ok := auth.GetUserFromContext(ctx)
	if !ok || user == nil {
		httpError(w, r, http.StatusUnauthorized, "Authentication required.", nil)
		return
	}
	if !auth.IsAdminSession(user) {
		httpError(w, r, http.StatusForbidden, "Admin access required.", nil)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxTeamFormBytes)
	if err := r.ParseForm(); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return
	}

	name := strings.TrimSpace(r.PostForm.Get("name"))
	email := strings.TrimSpace(r.PostForm.Get("email"))
	birthdate, err := parseOptionalBirthdate(r.PostForm.Get("birthdate"))
	if err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid birthdate.", err)
		return
	}

	// Validate input at handler level.
	if err := validateTeamMemberInput(name, email); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return
	}

	if err := h.db.UpdateTeamMember(ctx, memberID, name, email, birthdate); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	http.Redirect(w, r, "/team", http.StatusSeeOther)
}

func (h *Handler) handleTeamMemberPermanentWFHUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	memberID := chi.URLParam(r, "id")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxTeamFormBytes)
	if err := r.ParseForm(); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return
	}

	days := database.RecurringWFHDays{
		Monday:    parseCheckboxBool(r.PostForm.Get("recurring_wfh_monday")),
		Tuesday:   parseCheckboxBool(r.PostForm.Get("recurring_wfh_tuesday")),
		Wednesday: parseCheckboxBool(r.PostForm.Get("recurring_wfh_wednesday")),
		Thursday:  parseCheckboxBool(r.PostForm.Get("recurring_wfh_thursday")),
		Friday:    parseCheckboxBool(r.PostForm.Get("recurring_wfh_friday")),
	}

	_, err := h.db.GetMemberByID(ctx, memberID)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "team member not found", http.StatusNotFound)
		return
	}
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	if err := h.db.SetTeamMemberRecurringWFHDays(ctx, memberID, days); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	http.Redirect(w, r, "/team", http.StatusSeeOther)
}

// handleTeamMemberExemptUpdate toggles the is_exempt_from_assignment
// flag. The picker excludes exempt members from its candidate pool
// (see service.go isExemptFromAssignment check), so an admin who
// never wants this member picked as Assigned WFH can flip the
// checkbox once. POST /team/{id}/exempt. Body:
// is_exempt_from_assignment=1 when checked.
//
// Step 17 of plans/assigned-wfh-plan.md. The DB column and the
// SetTeamMemberExemptFromAssignment method shipped in Phase 1
// (migration 26); this handler is the form-side wiring that
// Phase 4 deferred.
func (h *Handler) handleTeamMemberExemptUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	memberID := chi.URLParam(r, "id")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxTeamFormBytes)
	if err := r.ParseForm(); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return
	}

	_, err := h.db.GetMemberByID(ctx, memberID)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "team member not found", http.StatusNotFound)
		return
	}
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	exempt := parseCheckboxBool(r.PostForm.Get("is_exempt_from_assignment"))
	if err := h.db.SetTeamMemberExemptFromAssignment(ctx, memberID, exempt); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	http.Redirect(w, r, "/team", http.StatusSeeOther)
}

func parseCheckboxBool(v string) bool {
	return v == "1" || v == "on" || strings.EqualFold(v, "true")
}

// guardAdminDemotion returns a non-zero HTTP status and error when demoting isCurrentlyAdmin
// to non-admin would violate the last-admin invariant.
func (h *Handler) guardAdminDemotion(ctx context.Context, isCurrentlyAdmin, makeAdmin bool) (int, error) {
	if !isCurrentlyAdmin || makeAdmin {
		return 0, nil
	}

	adminCount, err := h.db.GetQueries().CountAdmins(ctx)
	if err != nil {
		return http.StatusInternalServerError, err
	}

	if adminCount <= 1 {
		return http.StatusBadRequest, errors.New("cannot remove the last admin")
	}

	return 0, nil
}

func (h *Handler) handleUserAdminUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := chi.URLParam(r, "id")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxTeamFormBytes)
	if err := r.ParseForm(); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return
	}

	makeAdmin := r.PostForm.Get("is_admin") == "1"
	user, err := h.db.GetQueries().GetUserByID(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "user not found", http.StatusNotFound)
		return
	}

	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	isAdmin := auth.IsAdmin(user.IsAdmin)
	if status, guardErr := h.guardAdminDemotion(ctx, isAdmin, makeAdmin); guardErr != nil {
		http.Error(w, guardErr.Error(), status)
		return
	}

	if err = h.db.GetQueries().UpdateUser(ctx, sqlc.UpdateUserParams{
		Name:     user.Name,
		IsAdmin:  sql.NullInt64{Int64: boolToAdminInt(makeAdmin), Valid: true},
		IsActive: user.IsActive,
		ID:       user.ID,
	}); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	http.Redirect(w, r, "/team", http.StatusSeeOther)
}

func boolToAdminInt(isAdmin bool) int64 {
	if isAdmin {
		return 1
	}
	return 0
}

func (h *Handler) handleTeamMemberDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	memberID := chi.URLParam(r, "id")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if err := h.db.DeleteTeamMember(ctx, memberID); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	// Handle team change - update schedule.
	if err := h.maintenance.HandleTeamChange(ctx); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	http.Redirect(w, r, "/team", http.StatusSeeOther)
}
