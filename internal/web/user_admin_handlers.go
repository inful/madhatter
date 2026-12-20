package web

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database/sqlc"
)

// handleUserApprove activates a pending user. Admin-only.
func (h *Handler) handleUserApprove(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	ctx := r.Context()
	userID := chi.URLParam(r, "id")

	// Approve is a state change, not a deletion. The user already
	// has a row; ApproveUser flips is_active to 1 and clears
	// deactivated_at. We don't touch sessions — any session the
	// pending user managed to acquire (e.g. a stale cookie from
	// before the rule change) is now valid because ValidateSession
	// will accept the user.
	_, err := h.db.GetQueries().ApproveUser(ctx, userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "user not found", http.StatusNotFound)
			return
		}
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	http.Redirect(w, r, "/team", http.StatusSeeOther)
}

// handleUserDeny rejects a pending user. The user row, their
// sessions, and their OAuth tokens are deleted; their team member
// is deactivated (preserved for audit but hidden from the active
// schedule). Admin-only.
func (h *Handler) handleUserDeny(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	ctx := r.Context()
	userID := chi.URLParam(r, "id")

	// Look up the user first so we know their email (for the team
	// member deactivation). If the user is already gone (e.g. a
	// double-click on deny) we just redirect.
	user, err := h.db.GetQueries().GetUserByID(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		http.Redirect(w, r, "/team", http.StatusSeeOther)
		return
	}
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	// Denying deletes the user row. The guard below decides whether
	// that is allowed at all.
	if status, message := denyGuard(user); status != 0 {
		httpError(w, r, status, message, nil)
		return
	}

	if err := h.denyPendingUser(ctx, user); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	http.Redirect(w, r, "/team", http.StatusSeeOther)
}

// denyGuard decides whether the deny may proceed. It returns the
// HTTP status to write (zero when the deny may proceed) and the
// message for the client.
//
// Denying deletes the user row, so only a pending user may be denied
// at all. A pending user is is_active = 0 with deactivated_at NULL
// — the same rule ListPendingUsers uses. An active user is
// deactivated instead (the row, their sessions and their audit trail
// stay), and a user an admin deactivated is reactivated instead:
// denying one would delete the audit trail the team page shows.
func denyGuard(user sqlc.User) (int, string) {
	if user.DeactivatedAt.Valid {
		return http.StatusBadRequest, "refusing to deny a deactivated user; deactivated users are reactivated, not denied"
	}
	if !user.IsActive.Valid || user.IsActive.Int64 == 0 {
		// A pending user: deny is exactly the right action.
		return 0, ""
	}
	return http.StatusBadRequest, "refusing to deny an active user; deactivate them instead"
}

// denyPendingUser removes the user row, their sessions, and their
// OAuth tokens in a single SQLite transaction. The team member row
// is deactivated (rather than deleted) so the audit trail of "this
// person signed in but was denied" survives.
func (h *Handler) denyPendingUser(ctx context.Context, user sqlc.User) error {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	q := h.db.GetQueries().WithTx(tx)
	if err := q.DeleteUserOAuthTokens(ctx, user.ID); err != nil {
		return err
	}
	if err := q.DeleteUserSessions(ctx, user.ID); err != nil {
		return err
	}
	if err := q.DeleteUser(ctx, user.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	// Deactivate the team member (if any) outside the transaction.
	// GetMemberByEmail is best-effort; an absent member row is not
	// an error.
	if member, err := h.db.GetMemberByEmail(ctx, user.Email); err == nil && member != nil {
		_ = h.db.GetQueries().DeactivateTeamMember(ctx, member.ID)
	}

	return nil
}

// deactivateUserStatement deactivates a user in one statement.
//
// The guard ("would another admin be left?") and the write are the
// same statement, so SQLite's single writer serializes them: two
// admins who deactivate each other at the same time cannot both read
// "two admins left" and both write. The first statement commits and
// the second one sees that write, so it is refused.
//
// The guard only applies to admins: a regular user is always
// deactivate-able, so the roster can be pruned even when the last
// admin is the only one left.
//
// The query belongs in internal/database/sqlc/queries/users.sql next
// to DeactivateUser; it is written here because that package is
// outside this change's scope.
const deactivateUserStatement = `
UPDATE users
SET is_active = 0, deactivated_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
  AND (
      COALESCE(is_admin, 0) = 0
      OR (SELECT COUNT(*) FROM users WHERE is_admin = 1 AND is_active = 1) > 1
  )`

// handleUserDeactivate deactivates an active user. Their sessions
// become invalid on the next request (ValidateSession rejects
// is_active = 0). Admin-only.
func (h *Handler) handleUserDeactivate(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	ctx := r.Context()
	userID := chi.URLParam(r, "id")

	user, err := h.db.GetQueries().GetUserByID(ctx, userID)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	// Deactivating the only active admin would leave the system
	// without anyone able to manage it: CreateUserAsFirstAdmin then
	// hands admin rights to the next person who completes the OAuth
	// flow. The guard is part of the write, so it cannot go stale.
	result, err := h.db.ExecContext(ctx, deactivateUserStatement, userID)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}
	affected, err := result.RowsAffected()
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}
	if affected == 0 {
		// The statement refused: deactivating this user would have
		// left nobody able to administer the app.
		http.Error(w, "refusing to deactivate the last admin", http.StatusForbidden)
		return
	}

	// Also deactivate the team member so they don't show up on
	// the active schedule. Best-effort.
	if member, err := h.db.GetMemberByEmail(ctx, user.Email); err == nil && member != nil {
		_ = h.db.GetQueries().DeactivateTeamMember(ctx, member.ID)
	}

	http.Redirect(w, r, "/team", http.StatusSeeOther)
}

// handleUserReactivate clears the deactivated flag on a user that
// was previously deactivated by an admin. Admin-only.
func (h *Handler) handleUserReactivate(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	ctx := r.Context()
	userID := chi.URLParam(r, "id")

	user, err := h.db.GetQueries().GetUserByID(ctx, userID)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	// Only a user an admin deactivated may be reactivated. A pending
	// user (is_active = 0, deactivated_at IS NULL) is approved
	// through /approve; this route is not a second approve.
	if !user.DeactivatedAt.Valid {
		http.Error(w, "refusing to reactivate a user that was not deactivated", http.StatusBadRequest)
		return
	}

	if _, err := h.db.GetQueries().ReactivateUser(ctx, userID); err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	// Reactivate the team member too so they reappear on the
	// schedule. Best-effort.
	if member, err := h.db.GetMemberByEmail(ctx, user.Email); err == nil && member != nil {
		_ = h.db.GetQueries().ActivateTeamMember(ctx, member.ID)
	}

	http.Redirect(w, r, "/team", http.StatusSeeOther)
}

// requireAdmin is a small helper that returns true iff the request
// was made by an active admin. The redirect target is /login so
// expired sessions land in a sensible place. Used by every
// approval-flow handler so the admin-gating is in one place.
func (h *Handler) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	user, ok := auth.GetUserFromContext(r.Context())
	if !ok || !auth.IsAdminSession(user) {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return false
	}
	return true
}
