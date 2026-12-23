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

type teamUserView struct {
	ID    string
	Name  string
	Email string
	// OriginalEmail is the address the account had before it was moved
	// onto the member's address -- the one the identity provider
	// reported. The pending list shows it, so an admin can see that a
	// sign-up is not the colleague it looks like: the adoption makes
	// the account and the member share an address, and without this
	// the pending card is a verbatim copy of the member above it.
	OriginalEmail string
	IsAdmin       bool
	IsActive      bool
	Deactivated   bool
	CreatedAt     string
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
	if err := ValidateTeamMemberInput(name, email); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return
	}

	_, err := h.db.AddTeamMember(ctx, name, email, birthdate)
	if err != nil {
		// The email is the member's identity and it is unique: a
		// second member with the same address is a mistake the admin
		// can see and correct, not a server fault.
		if errors.Is(err, database.ErrTeamMemberExists) {
			http.Error(w, "a team member with that email already exists", http.StatusBadRequest)
			return
		}
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	if err := h.maintenance.HandleTeamChange(ctx); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	SetFlash(w, r, "/team", Flash{
		Kind:   FlashKindReportMemberAdded,
		Reason: "Team member added.",
	})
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

	// The outcome of the last action on this page: the team member
	// was added, and the reader is told so.
	applyOutcomeFlash(r, data)

	// The name filter. The rota list is a wall of forms, so finding
	// one person meant scrolling the page.
	nameFilter := strings.TrimSpace(r.URL.Query().Get("name"))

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
	// UTC: the app's day is the UTC day, and the subscription
	// timestamps are UTC.
	since := time.Now().UTC().AddDate(0, 0, -activeSubscriptionDays)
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
			ID:            u.ID,
			Name:          u.Name,
			Email:         u.Email,
			OriginalEmail: u.OriginalEmail.String,
			IsAdmin:       auth.IsAdmin(u.IsAdmin),
			IsActive:      u.IsActive.Valid && u.IsActive.Int64 == 1,
			Deactivated:   u.DeactivatedAt.Valid,
			CreatedAt:     formatUserCreatedAt(u.CreatedAt),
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

// ValidateTeamMemberInput validates name and email inputs.
//
// Exported so the API can use the same rules: the API had its own,
// looser copy that checked only the control characters, so an empty
// name reached the database layer and an unparseable email was
// stored. One validator, one answer.
func ValidateTeamMemberInput(name, email string) error {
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
	// free to assume the input is structurally clean. The check
	// lives in the database package so the API's team endpoints
	// refuse the same values.
	if err := database.RejectControlCharacters("name", name); err != nil {
		return err
	}
	if err := database.RejectControlCharacters("email", email); err != nil {
		return err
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
	if err := ValidateTeamMemberInput(name, email); err != nil {
		httpError(w, r, http.StatusBadRequest, "Invalid request.", err)
		return
	}

	if err := h.db.UpdateTeamMember(ctx, memberID, name, email, birthdate); err != nil {
		teamMemberUpdateError(w, r, err)
		return
	}

	http.Redirect(w, r, "/team", http.StatusSeeOther)
}

// teamMemberUpdateError turns a failed member update into the answer
// the admin sees.
//
// The email is the member's identity and it is unique: a second
// member with the same address is a mistake the admin can see and
// correct, not a server fault. The address may also be another
// person's LOGIN account — no member has it, and saying so saves the
// admin a hunt for one that is not there.
func teamMemberUpdateError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, database.ErrTeamMemberExists):
		http.Error(w, "a team member with that email already exists", http.StatusBadRequest)
	case errors.Is(err, database.ErrAccountExists):
		http.Error(w, "that address belongs to another login account", http.StatusBadRequest)
	default:
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
	}
}

func (h *Handler) handleTeamMemberPermanentWFHUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	memberID := chi.URLParam(r, "id")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if !h.requireAdminSession(w, r) {
		return
	}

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

	// The rows the materialiser wrote for the days that are no longer
	// contractual would keep the member off the rota for a week: the
	// materialiser only ever inserts, so an obsolete row survives
	// until the settlement window rolls past it. They are withdrawn
	// before the new days are written — the days the withdrawal
	// compares against are the ones on file.
	user := mustGetUser(ctx)
	if _, err := h.db.WithdrawRecurringWFHNoLongerContractual(ctx, memberID, days, user.UserID); err != nil {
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

	if !h.requireAdminSession(w, r) {
		return
	}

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

func (h *Handler) handleUserAdminUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := chi.URLParam(r, "id")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if !h.requireAdminSession(w, r) {
		return
	}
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

	// The last-admin guard and the demotion are ONE statement: the
	// database refuses the write that would leave the installation
	// without an administrator. A guard that counts the admins and a
	// write that demotes one are two statements, and nothing
	// serializes them — two admins who demote each other at the same
	// moment both read "two admins left" and both write, and the next
	// person who completes the OAuth flow is handed is_admin=1 by
	// CreateUserAsFirstAdmin.
	if makeAdmin {
		if err := h.db.GetQueries().UpdateUser(ctx, sqlc.UpdateUserParams{
			Name:     user.Name,
			IsAdmin:  sql.NullInt64{Int64: 1, Valid: true},
			IsActive: user.IsActive,
			ID:       user.ID,
		}); err != nil {
			httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
			return
		}
	} else if _, err := h.db.GetQueries().DemoteUserUnlessLastAdmin(ctx, user.ID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "cannot remove the last admin", http.StatusBadRequest)
			return
		}
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	http.Redirect(w, r, "/team", http.StatusSeeOther)
}

func (h *Handler) handleTeamMemberDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	memberID := chi.URLParam(r, "id")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if !h.requireAdminSession(w, r) {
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
