package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
)

// UserService handles user-related operations.
type UserService struct {
	db *sqlc.Queries
}

// NewUserService creates a new user service.
func NewUserService(db *sqlc.Queries) *UserService {
	return &UserService{
		db: db,
	}
}

// IsUserActive reports whether a user row is currently active (not
// pending admin approval and not admin-deactivated). The callback
// uses this to decide whether to issue a session or render the
// pending-approval page.
func IsUserActive(u *sqlc.User) bool {
	return u != nil && u.IsActive.Valid && u.IsActive.Int64 == 1
}

// GetOrCreateUser finds a user by provider info or creates a new one.
// New users are created pending (is_active = 0) by CreateUserAsFirstAdmin
// unless they are the very first user in the system, which is
// bootstrapped as active + admin so the operator can log in. Callers
// (the OAuth callback) should check IsUserActive on the returned user
// and refuse to issue a session for a pending one.
//
// The account is found by (provider, provider_id), so the identity
// provider's address may move on without the account following it:
// the address on file is the one the app uses (see EnsureTeamMember).
func (us *UserService) GetOrCreateUser(ctx context.Context, userInfo *UserInfo, providerName string) (*sqlc.User, error) {
	// Try to find existing user by provider
	existingUser, err := us.db.GetUserByProvider(ctx, sqlc.GetUserByProviderParams{
		Provider:   providerName,
		ProviderID: userInfo.ID,
	})
	if err == nil {
		return &existingUser, nil
	}

	// If not found, check if user exists by email
	existingUserByEmail, err := us.db.GetUserByEmail(ctx, userInfo.Email)
	if err == nil {
		if providerName == "fake" {
			return &existingUserByEmail, nil
		}

		// User exists with same email but different provider
		// Don't allow login with different provider - this could be a security issue
		return nil, fmt.Errorf("user with email %s already exists with provider %s, cannot login with %s",
			userInfo.Email, existingUserByEmail.Provider, providerName)
	}

	// Create new user
	userID := uuid.New().String()

	// Use atomic query that checks admin count and creates user in one operation.
	// The first-ever user becomes active + admin; everyone else is
	// pending (is_active = 0) until an admin approves them.
	newUser, err := us.db.CreateUserAsFirstAdmin(ctx, sqlc.CreateUserAsFirstAdminParams{
		ID:         userID,
		Email:      userInfo.Email,
		Name:       userInfo.Name,
		Provider:   providerName,
		ProviderID: userInfo.ID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create user: %w", err)
	}

	return &newUser, nil
}

// ErrAccountAddressConflict says a team member is already on file
// under a different address: the same person signing in through a
// second provider, or the provider's user id changing.
//
// The sign-in is refused. The account that already holds the member is
// the one that works, and creating a second member row for the same
// person would put them on the rota twice.
//
// The sign-in is refused here too when the address on file is nobody's
// and a member carries the sign-in's display name: a display name is
// text the identity provider lets a person set, so it cannot identify
// a member. An admin puts the address on the team page instead.
var ErrAccountAddressConflict = errors.New("a team member with this name is already on file under another address")

// EnsureTeamMember ensures a corresponding team member exists for an
// authenticated user.
//
// The address on file is the identity: the account's address is the
// member's address. The identity provider's address may move on — a
// new mailbox, a corrected spelling — and the app follows the
// account: the member row the account's address points at is kept.
// Looking the member up by the provider's address instead found
// nothing and inserted a SECOND member row: the rota carried two
// rows for one person, the headcount was wrong, and the member's
// leave, WFH and notifications stayed on the old row.
//
// isActive is the account's is_active flag — when false (pending
// admin approval), the team member is created or looked up but a
// deactivated team member is NOT reactivated, so the admin can see
// pending users on the team page without silently restoring access.
//
// If the member exists and isActive is true, the member is
// reactivated (if inactive) but its existing display name is
// preserved.
// If not, it will be created.
func (us *UserService) EnsureTeamMember(ctx context.Context, account *sqlc.User, userInfo *UserInfo, isActive bool) error {
	name, _, err := normalizeUserIdentity(userInfo)
	if err != nil {
		return err
	}

	// The account's address is the member's address — the two rows
	// are linked by it, and the session carries the account.
	if account == nil || account.Email == "" {
		return errors.New("the account has no address")
	}
	email := account.Email

	member, err := us.db.GetMemberByEmail(ctx, email)
	if err == nil {
		return us.syncTeamMember(ctx, member, isActive)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("failed to look up team member: %w", err)
	}

	// The address on file matches no member. The person may already
	// be on the team under another address: the admin typed one and
	// the identity provider reports another.
	//
	// A display name is not an identity — it is text the identity
	// provider lets a person set, so anyone can carry a colleague's.
	// The old code adopted the member whose name matched, which moved
	// the account's address onto the member's: a colleague who set
	// their display name to "Ann" signed in as Ann, took her rota,
	// her leave and her WFH quota, and locked the real Ann out of
	// the app for good. The name is therefore never allowed to move
	// an address. It only tells the sign-in that an admin has to
	// sort the team page out first.
	collides, err := us.nameTakenOnTeam(ctx, name)
	if err != nil {
		return err
	}
	if collides {
		return ErrAccountAddressConflict
	}

	if err := us.insertOrSync(ctx, name, email, isActive); err != nil {
		return err
	}
	return nil
}

// nameTakenOnTeam reports whether an active member already carries
// the given display name.
//
// The name is compared the way the team page compares it: case
// insensitive, otherwise exact. It is not an identity — it only says
// "there is somebody on the team with this name", which is enough to
// send the sign-in to an admin and refuse it.
func (us *UserService) nameTakenOnTeam(ctx context.Context, name string) (bool, error) {
	members, err := us.db.GetActiveMembersByName(ctx, name)
	if err != nil {
		return false, fmt.Errorf("failed to look up team member by name: %w", err)
	}
	return len(members) > 0, nil
}

// insertOrSync creates the member row for a sign-in that matches no
// member on file.
//
// The insert can lose a race with another sign-in for the same
// address: the row is then already there, and the caller syncs it.
func (us *UserService) insertOrSync(ctx context.Context, name, email string, isActive bool) error {
	if err := us.insertTeamMember(ctx, name, email, isActive); err == nil {
		return nil
	} else if isUniqueConstraint(err) {
		member, fetchErr := us.db.GetMemberByEmail(ctx, email)
		if fetchErr != nil {
			return fmt.Errorf("failed to fetch team member after unique constraint: %w", fetchErr)
		}
		return us.syncTeamMember(ctx, member, isActive)
	} else {
		return fmt.Errorf("failed to create team member: %w", err)
	}
}

func normalizeUserIdentity(userInfo *UserInfo) (string, string, error) {
	if userInfo == nil {
		return "", "", errors.New("userInfo is required")
	}

	name := strings.TrimSpace(userInfo.Name)
	email := strings.TrimSpace(userInfo.Email)
	if name == "" || email == "" {
		return "", "", errors.New("userInfo name and email are required")
	}
	// The name is the identity provider's display name, so it is text
	// the provider chose: a newline in it would end the ICS SUMMARY
	// line in every calendar client's feed. The storage layer refuses
	// it too; this is the same rule at the boundary.
	if err := database.RejectControlCharacters("name", name); err != nil {
		return "", "", err
	}

	return name, email, nil
}

// insertTeamMember creates the team member row for a user.
//
// A pending sign-up (isActive false) is inserted with is_active = 0:
// the row exists so the admin sees the person on the team page, but an
// unapproved member must never reach the rota, the presence snapshot
// or a calendar feed. An approved user is inserted active.
func (us *UserService) insertTeamMember(ctx context.Context, name, email string, isActive bool) error {
	id := uuid.New().String()
	if !isActive {
		_, err := us.db.AddPendingTeamMember(ctx, sqlc.AddPendingTeamMemberParams{
			ID:    id,
			Name:  name,
			Email: email,
		})
		return err
	}
	_, err := us.db.AddTeamMember(ctx, sqlc.AddTeamMemberParams{ID: id, Name: name, Email: email})
	return err
}

func (us *UserService) syncTeamMember(ctx context.Context, member sqlc.TeamMember, isActive bool) error {
	if !isActive {
		// Pending user — leave the team member's activation state
		// alone so the admin can see who is awaiting approval.
		return nil
	}
	if member.IsActive.Valid && member.IsActive.Int64 == 0 {
		if err := us.db.ActivateTeamMember(ctx, member.ID); err != nil {
			return fmt.Errorf("failed to activate team member: %w", err)
		}
	}

	return nil
}

func isUniqueConstraint(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "UNIQUE")
}
