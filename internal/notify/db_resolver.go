package notify

import (
	"context"
	"errors"

	"github.com/inful/madhatter/internal/database"
)

// DBResolver resolves notification recipients from the database.
//
// It lives here, not in the API package, so that every process that
// writes notifications — the server and the CLI — resolves the same
// way. A second copy would drift.
type DBResolver struct {
	db *database.DB
}

// NewDBResolver returns a resolver backed by the given database.
func NewDBResolver(db *database.DB) *DBResolver {
	return &DBResolver{db: db}
}

// ResolveByID implements notify.RecipientResolver.
func (r *DBResolver) ResolveByID(ctx context.Context, memberID string) (string, string, error) {
	if memberID == "" {
		return "", "", errors.New("empty member id")
	}
	m, err := r.db.GetMemberByID(ctx, memberID)
	if err != nil {
		return "", "", err
	}
	if m == nil {
		return "", "", errors.New("member not found: " + memberID)
	}
	return m.Email, m.Name, nil
}

// EmailEnabled implements notify.RecipientResolver. Returns true when
// the member has not disabled email. A lookup error is returned to
// the caller, which then defaults to "enabled" (so a transient DB
// issue never silently drops notifications).
func (r *DBResolver) EmailEnabled(ctx context.Context, memberID string) (bool, error) {
	if memberID == "" {
		return true, nil
	}
	return r.db.IsNotificationEmailEnabled(ctx, memberID)
}

// ListActiveAdmins implements notify.RecipientResolver. Returns the
// (id, name) pair for every active admin so events that fan out to
// the admin group (e.g. a new user awaiting approval) can resolve
// their recipients without a separate call site.
func (r *DBResolver) ListActiveAdmins(ctx context.Context) ([]AdminRef, error) {
	users, err := r.db.GetQueries().ListAdminUsers(ctx)
	if err != nil {
		return nil, err
	}
	refs := make([]AdminRef, 0, len(users))
	for i := range users {
		// ResolveByID looks the recipient up in team_members, so the
		// ref must carry the *member* id. users.id and team_members.id
		// are unrelated UUIDs: returning the user id made every admin
		// resolve to "member not found" and the event was skipped.
		member, mErr := r.db.GetMemberByEmail(ctx, users[i].Email)
		if mErr != nil || member == nil {
			continue
		}
		refs = append(refs, AdminRef{ID: member.ID, Name: member.Name})
	}
	return refs, nil
}
