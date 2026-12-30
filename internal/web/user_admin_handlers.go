package web

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/database/sqlc"
)

// handleUserApprove activates a pending user. Admin-only.
func (h *Handler) handleUserApprove(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdminSession(w, r) {
		return
	}
	ctx := r.Context()
	userID := chi.URLParam(r, "id")

	// A deactivated user comes back through /reactivate, not through
	// /approve: approve clears deactivated_at, and it must not be a
	// second way back in.
	user, err := h.db.GetQueries().GetUserByID(ctx, userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "user not found", http.StatusNotFound)
			return
		}
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}
	if user.DeactivatedAt.Valid {
		http.Error(w, "refusing to approve a deactivated user; deactivated users are reactivated, not approved",
			http.StatusBadRequest)
		return
	}

	// Approve is a state change, not a deletion. The user already
	// has a row; ApproveUser flips is_active to 1 and clears
	// deactivated_at. We don't touch sessions — any session the
	// pending user managed to acquire (e.g. a stale cookie from
	// before the rule change) is now valid because ValidateSession
	// will accept the user.
	approved, err := h.db.GetQueries().ApproveUser(ctx, userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "user not found", http.StatusNotFound)
			return
		}
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	// The OAuth callback creates the team member row of a pending
	// sign-up with is_active = 0 — an unapproved member must not be
	// on the rota — so the approval gives the approved account its
	// member row.
	h.approveTeamMember(ctx, userID, approved)

	http.Redirect(w, r, "/team", http.StatusSeeOther)
}

// approveTeamMember gives the approved account its team member row.
//
// A pending sign-up that went through the OAuth callback already has
// one, with is_active = 0 — an unapproved member must not be on the
// rota — so the approval activates it.
//
// A sign-up that was refused never got that row: the sign-in was
// refused because a member on the team carries the same display name,
// and a display name is not an identity. The account is still there
// for the admin to approve, so the approval writes the row — the
// admin has seen the pending card and decided — or the account is
// approved and the person is on no rota and cannot sign in.
func (h *Handler) approveTeamMember(ctx context.Context, userID string, approved sqlc.User) {
	member, memberErr := h.db.GetMemberByEmail(ctx, approved.Email)
	switch {
	case memberErr == nil && member != nil:
		if activateErr := h.db.GetQueries().ActivateTeamMember(ctx, member.ID); activateErr != nil {
			slog.Error("failed to activate the approved user's team member",
				"user_id", userID, "member_id", member.ID, "error", activateErr)
		}
	case errors.Is(memberErr, sql.ErrNoRows):
		if _, createErr := h.db.AddTeamMember(ctx, approved.Name, approved.Email, nil); createErr != nil {
			slog.Error("failed to create the approved user's team member",
				"user_id", userID, "email", approved.Email, "error", createErr)
		}
	}
}

// handleUserDeny rejects a pending user. The user row, their
// sessions, and their OAuth tokens are deleted; their team member
// is deactivated (preserved for audit but hidden from the active
// schedule). Admin-only.
func (h *Handler) handleUserDeny(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdminSession(w, r) {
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

// denyPendingUser removes the user row and their sessions in a single
// SQLite transaction. The team member row is deactivated (rather than
// deleted) so the audit trail of "this person signed in but was
// denied" survives.
func (h *Handler) denyPendingUser(ctx context.Context, user sqlc.User) error {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	q := h.db.GetQueries().WithTx(tx)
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
	//
	// An ACTIVE member row is left alone: the sign-up that was denied
	// may have been adopted onto a colleague's row (the sign-in's
	// address moved onto the member's), and deactivating that row
	// would take a colleague off the rota over a duplicate sign-up.
	if member, err := h.db.GetMemberByEmail(ctx, user.Email); err == nil && member != nil {
		if member.IsActive {
			// Already active: this row is not the denied sign-up's.
			return nil
		}
		if deactivateErr := h.db.GetQueries().DeactivateTeamMember(ctx, member.ID); deactivateErr != nil {
			slog.Error("failed to deactivate the user's team member",
				"user_id", user.ID, "member_id", member.ID, "error", deactivateErr)
		}
	}

	return nil
}

// handleUserDeactivate deactivates an active user. Their sessions
// become invalid on the next request (ValidateSession rejects
// is_active = 0). Admin-only.
func (h *Handler) handleUserDeactivate(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdminSession(w, r) {
		return
	}
	ctx := r.Context()
	userID := chi.URLParam(r, "id")

	user, err := h.db.GetQueries().GetUserByID(ctx, userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "user not found", http.StatusNotFound)
			return
		}
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}

	// Deactivating the only active admin would leave the system
	// without anyone able to manage it: CreateUserAsFirstAdmin then
	// hands admin rights to the next person who completes the OAuth
	// flow. The guard is part of the write, so it cannot go stale.
	// The guard and the write are one statement, so SQLite's single
	// writer serializes them: two admins who deactivate each other at
	// the same time cannot both write. The second one is refused.
	deactivated, err := h.db.DeactivateUserUnlessLastAdmin(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		// The statement refused: deactivating this user would have
		// left nobody able to administer the app.
		http.Error(w, "refusing to deactivate the last admin", http.StatusForbidden)
		return
	}
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, "Internal server error.", err)
		return
	}
	_ = deactivated

	// Also deactivate the team member so they don't show up on
	// the active schedule. Best-effort, but the failure is logged:
	// a member left on the rota after their login was deactivated is
	// exactly what an operator needs to see.
	if member, err := h.db.GetMemberByEmail(ctx, user.Email); err == nil && member != nil {
		if deactivateErr := h.db.GetQueries().DeactivateTeamMember(ctx, member.ID); deactivateErr != nil {
			slog.Error("failed to deactivate the user's team member",
				"user_id", userID, "member_id", member.ID, "error", deactivateErr)
		}
	}

	http.Redirect(w, r, "/team", http.StatusSeeOther)
}

// handleUserReactivate clears the deactivated flag on a user that
// was previously deactivated by an admin. Admin-only.
func (h *Handler) handleUserReactivate(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdminSession(w, r) {
		return
	}
	ctx := r.Context()
	userID := chi.URLParam(r, "id")

	user, err := h.db.GetQueries().GetUserByID(ctx, userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "user not found", http.StatusNotFound)
			return
		}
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
	// schedule. Best-effort, but the failure is logged.
	if member, err := h.db.GetMemberByEmail(ctx, user.Email); err == nil && member != nil {
		if activateErr := h.db.GetQueries().ActivateTeamMember(ctx, member.ID); activateErr != nil {
			slog.Error("failed to reactivate the user's team member",
				"user_id", userID, "member_id", member.ID, "error", activateErr)
		}
	}

	http.Redirect(w, r, "/team", http.StatusSeeOther)
}
