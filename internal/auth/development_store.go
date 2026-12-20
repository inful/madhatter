package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/database/sqlc"
)

// The development login page promises: "If no users exist yet, a
// default dev@example.com admin is used". The store honors that
// promise — it offers the default user when the database has nobody
// else to offer, and it creates that user on the spot when the
// selection is resolved.
const (
	// DefaultDevelopmentUserEmail is the email of the default
	// development user.
	DefaultDevelopmentUserEmail = "dev@example.com"
	// DefaultDevelopmentUserName is the display name of the default
	// development user.
	DefaultDevelopmentUserName = "Development User"
)

// DevelopmentUserStore backs the development-mode fake provider: it
// lists the users the dev login page offers and resolves the
// selection into the user info the OAuth callback needs.
//
// This is a development-mode path only. The production OAuth flow
// never touches it.
type DevelopmentUserStore struct {
	queries *sqlc.Queries
}

// NewDevelopmentUserStore returns a store backed by the given
// queries.
func NewDevelopmentUserStore(queries *sqlc.Queries) *DevelopmentUserStore {
	return &DevelopmentUserStore{queries: queries}
}

// Resolve looks up a development-mode user by the key submitted from
// the dev login page. The key is normally an email; the users table
// is tried first and the team_members table second, so
// pending-approval accounts are still pickable in development.
//
// The key is trimmed before it is looked up: the dev login page puts
// the email in a form field, and a stray space must not send the
// lookup down another path.
//
// When the key is the default development user and the database does
// not have it yet, the user is created — with the same "first user
// becomes admin" rule the OAuth path uses — so a fresh development
// database can log in.
func (s *DevelopmentUserStore) Resolve(ctx context.Context, key string) (*UserInfo, error) {
	normalizedKey := strings.TrimSpace(key)
	if normalizedKey == "" {
		return nil, errors.New("selected user key is required")
	}

	user, err := s.queries.GetUserByEmail(ctx, normalizedKey)
	if err == nil {
		// The row is returned as it is. A pending or deactivated
		// user must not be able to log in, and the OAuth callback
		// answers them with the pending-approval page — the same
		// answer the production flow gives.
		return userInfoFromUser(user), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	// No user row: a team member may still be pickable, and the
	// default development user is created on the spot.
	info, memberErr := s.resolveTeamMember(ctx, normalizedKey)
	if memberErr == nil {
		return info, nil
	}
	if !errors.Is(memberErr, sql.ErrNoRows) {
		return nil, memberErr
	}

	// Neither table has the user. The default development user is
	// created on the spot — the login page offers it whenever the
	// database has nobody else to offer.
	if normalizedKey == DefaultDevelopmentUserEmail {
		return s.resolveDefaultUser(ctx)
	}
	return nil, memberErr
}

// resolveTeamMember is the fallback branch of Resolve: a team member
// without a users row is still pickable in development.
func (s *DevelopmentUserStore) resolveTeamMember(ctx context.Context, normalizedKey string) (*UserInfo, error) {
	member, err := s.queries.GetMemberByEmail(ctx, normalizedKey)
	if err != nil {
		return nil, err
	}
	if member.IsActive.Valid && member.IsActive.Int64 == 0 {
		return nil, fmt.Errorf("user %q is inactive", normalizedKey)
	}
	return &UserInfo{
		ID:       member.Email,
		Email:    member.Email,
		Name:     member.Name,
		Username: member.Name,
	}, nil
}

// resolveDefaultUser returns the default development user, creating
// it when the database does not have it yet.
//
// The user is created with CreateUserAsFirstAdmin: the first user of
// an empty database becomes an active admin, exactly like the OAuth
// path does. The lookup comes first, so a second call returns the
// same user rather than a second one.
//
// A row that exists is returned as it is. An admin who deactivated
// the default user meant it: the row is not activated again, and the
// callback answers with the pending-approval page.
func (s *DevelopmentUserStore) resolveDefaultUser(ctx context.Context) (*UserInfo, error) {
	user, err := s.queries.GetUserByEmail(ctx, DefaultDevelopmentUserEmail)
	if err == nil {
		return userInfoFromUser(user), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("failed to look up the default development user: %w", err)
	}

	userID := uuid.New().String()
	created, err := s.queries.CreateUserAsFirstAdmin(ctx, sqlc.CreateUserAsFirstAdminParams{
		ID:         userID,
		Email:      DefaultDevelopmentUserEmail,
		Name:       DefaultDevelopmentUserName,
		Provider:   FakeProviderName,
		ProviderID: userID,
	})
	if err == nil {
		return userInfoFromUser(created), nil
	}
	if !isUniqueConstraint(err) {
		return nil, fmt.Errorf("failed to create the default development user: %w", err)
	}
	// Another request created it first: read the row it wrote.
	existing, err := s.queries.GetUserByEmail(ctx, DefaultDevelopmentUserEmail)
	if err != nil {
		return nil, fmt.Errorf("failed to read the default development user: %w", err)
	}
	return userInfoFromUser(existing), nil
}

// List returns the union of active users and active team members
// (deduped by email), sorted for stable presentation in the dev
// login picker.
func (s *DevelopmentUserStore) List(ctx context.Context) ([]DevelopmentLoginUser, error) {
	byEmail, err := s.collectDevUsers(ctx)
	if err != nil {
		return nil, err
	}
	return sortedDevUsers(byEmail), nil
}

// collectDevUsers loads both the active users and the active team
// members and merges them into a single map keyed by email. The
// users table wins on collisions so admin status is preserved.
func (s *DevelopmentUserStore) collectDevUsers(ctx context.Context) (map[string]DevelopmentLoginUser, error) {
	byEmail := make(map[string]DevelopmentLoginUser)

	users, err := s.queries.ListActiveUsers(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	for i := range users {
		byEmail[users[i].Email] = DevelopmentLoginUser{
			Key:     users[i].Email,
			Name:    users[i].Name,
			Email:   users[i].Email,
			IsAdmin: IsAdmin(users[i].IsAdmin),
		}
	}

	members, err := s.queries.GetActiveTeamMembers(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	for i := range members {
		if _, exists := byEmail[members[i].Email]; exists {
			continue
		}
		byEmail[members[i].Email] = DevelopmentLoginUser{
			Key:   members[i].Email,
			Name:  members[i].Name,
			Email: members[i].Email,
		}
	}
	return byEmail, nil
}

// sortedDevUsers turns the byEmail map into a stable, sorted slice.
// Sorting runs through devUsersByNameEmail so the comparator gets
// its own cyclop budget.
func sortedDevUsers(byEmail map[string]DevelopmentLoginUser) []DevelopmentLoginUser {
	devUsers := make([]DevelopmentLoginUser, 0, len(byEmail))
	for _, user := range byEmail {
		devUsers = append(devUsers, user)
	}
	sort.Slice(devUsers, func(i, j int) bool {
		return devUsersByNameEmail(devUsers[i], devUsers[j])
	})
	return devUsers
}

// devUsersByNameEmail is the comparator body — name asc, then email
// asc for deterministic ordering when names tie. Extracted so the
// if/return structure gets its own cyclop budget separate from the
// surrounding sort.Slice wrapper.
func devUsersByNameEmail(a, b DevelopmentLoginUser) bool {
	if a.Name == b.Name {
		return a.Email < b.Email
	}
	return a.Name < b.Name
}

// userInfoFromUser projects a sqlc.User row onto the UserInfo shape
// the fake provider hands back to the auth callback.
func userInfoFromUser(user sqlc.User) *UserInfo {
	return &UserInfo{
		ID:       user.ID,
		Email:    user.Email,
		Name:     user.Name,
		Username: user.Name,
	}
}
