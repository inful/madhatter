package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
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

// ErrAccountAddressConflict says the person is on the team, but the
// address on file belongs to another login account: the same person
// signing in through a second provider, or the provider's user id
// changing.
//
// The sign-in is refused. The account that already holds the member is
// the one that works, and creating a second member row for the same
// person would put them on the rota twice.
var ErrAccountAddressConflict = errors.New("this person already has an account with another address")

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
	// the identity provider reports another. Adopting that member
	// keeps one person on one row — a second row would put them on
	// the rota twice, and the headcount, the on-site floor and the
	// seat-cap picker would count them twice.
	adopted, err := us.resolveAdoption(ctx, account, name, isActive)
	if err != nil {
		return err
	}
	if adopted {
		return nil
	}

	if err := us.insertOrSync(ctx, name, email, isActive); err != nil {
		return err
	}
	return nil
}

// resolveAdoption tries to link the account to the member already on
// file. It reports whether the account now shares that member's
// address, and refuses the sign-in when the address belongs to
// another login account: inserting a member row then would put one
// person on the rota twice, which is what the adoption exists to
// prevent.
func (us *UserService) resolveAdoption(ctx context.Context, account *sqlc.User, name string, isActive bool) (bool, error) {
	adoption, err := us.adoptMemberByName(ctx, account, name, isActive)
	if err != nil {
		return false, err
	}
	switch adoption {
	case adoptionDone:
		return true, nil
	case adoptionConflict:
		// The member is on file and the address belongs to another
		// login account — the same person signing in through a second
		// provider, or the provider's user id changing. The account
		// that already holds the member is the one that works.
		return false, ErrAccountAddressConflict
	case adoptionNone:
		// No member carries the name: the caller creates one.
		return false, nil
	}
	return false, nil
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

// adoptMemberByName links the account to the member whose display
// name matches the identity provider's, when exactly one active
// member carries that name.
//
// The account follows the member: the address on file is the
// identity, and the account row moves onto it. Two members with the
// same name are not the same person, and an address another account
// already holds is not this person's, so nothing is adopted and the
// caller falls back to inserting a member row.
// adoptionResult says what the adoption did.
type adoptionResult int

const (
	// adoptionNone: no member carries the sign-in's name, so the
	// caller creates a member row.
	adoptionNone adoptionResult = iota
	// adoptionDone: the account now shares the member's address.
	adoptionDone
	// adoptionConflict: the member is on file, but the address belongs
	// to another login account. The sign-in is refused: creating a
	// member row here would put one person on the rota twice.
	adoptionConflict
)

// adoptMemberByName links the account to the member whose display
// name matches the identity provider's, when exactly one active
// member carries that name.
//
// The account follows the member: the address on file is the
// identity, and the account row moves onto it. Two members with the
// same name are not the same person, so nothing is adopted and the
// caller falls back to inserting a member row.
//
// The name alone is not enough: it is text the person sets in their
// provider profile, so anyone can carry a colleague's. The adoption
// therefore also needs the provider's address to be on the member's
// domain — the colleague whose mailbox moved stays on the domain,
// and an attacker on another one does not. Without this, a sign-in
// with the display name "Ann" moved the account onto ann@corp.example:
// the real Ann was locked out of the app, and once an admin approved
// the pending account the attacker was Ann on the rota.
func (us *UserService) adoptMemberByName(ctx context.Context, account *sqlc.User, name string, isActive bool) (adoptionResult, error) {
	members, err := us.db.GetActiveMembersByName(ctx, name)
	if err != nil {
		return adoptionNone, fmt.Errorf("failed to look up team member by name: %w", err)
	}
	if len(members) != 1 {
		return adoptionNone, nil
	}
	member := members[0]
	if member.Email == account.Email {
		return adoptionNone, nil
	}

	// The address the provider reported is on another domain than the
	// member's: this is a different person who happens to carry the
	// same display name. Nothing is adopted, so the caller gives the
	// sign-up a row of its own and the colleague keeps hers.
	if !sameEmailDomain(account.Email, member.Email) {
		slog.WarnContext(ctx, "sign-in name matches a team member but the address is on another domain",
			"provider_name", name, "provider_domain", emailDomain(account.Email),
			"member_domain", emailDomain(member.Email))
		return adoptionNone, nil
	}

	// The address belongs to another login account: that account
	// resolves to this member, so it is not this person's to take.
	// The sign-in is refused rather than answered with a second
	// member row.
	if _, err := us.db.GetUserByEmail(ctx, member.Email); err == nil {
		return adoptionConflict, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return adoptionNone, fmt.Errorf("failed to look up the account on the member's address: %w", err)
	}

	if err := us.db.MoveAccountToAddress(ctx, sqlc.MoveAccountToAddressParams{
		NewEmail: member.Email,
		OldEmail: account.Email,
	}); err != nil {
		return adoptionNone, fmt.Errorf("failed to link the login account to the team member: %w", err)
	}
	if err := us.syncTeamMember(ctx, member, isActive); err != nil {
		return adoptionNone, err
	}
	return adoptionDone, nil
}

// emailDomain returns the domain part of an address, lower-cased.
// It returns the empty string for an address that has no domain.
func emailDomain(address string) string {
	_, domain, ok := strings.Cut(strings.TrimSpace(address), "@")
	if !ok {
		return ""
	}
	return strings.ToLower(domain)
}

// sameEmailDomain reports whether two addresses sit on the same
// domain, ignoring case.
//
// The rule the adoption uses: a colleague whose mailbox moved stays
// on the company's domain, and a stranger who carries a colleague's
// display name does not.
func sameEmailDomain(a, b string) bool {
	aDomain := emailDomain(a)
	bDomain := emailDomain(b)
	return aDomain != "" && aDomain == bDomain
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
