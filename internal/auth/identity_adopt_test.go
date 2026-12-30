package auth

import (
	"context"
	"database/sql"
	"testing"

	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEnsureTeamMember_AnAddressHeldByAnotherAccountRefusesTheSignIn
// pins that the same person signing in through a second provider does
// not get a second rota row.
//
// Ann is on the team at ann@corp.example and a Forgejo account already
// holds that address. Ann signs in through GitLab: the address on
// file matches no member, a member carries the sign-in's name, and the
// sign-in is refused. Before, the refusal fell through to the insert
// the adoption exists to prevent: a second "Ann" row, and a headcount
// that counts her twice.
func TestEnsureTeamMember_AnAddressHeldByAnotherAccountRefusesTheSignIn(t *testing.T) {
	db := setupTestDB(t)
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")

	ctx := context.Background()
	_, err := db.AddTeamMember(ctx, "Ann", "ann@corp.example", nil)
	require.NoError(t, err)
	// The Forgejo account that already holds the member's address.
	_, err = db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "forgejo-1",
		Email:      "ann@corp.example",
		Name:       "Ann",
		Provider:   "forgejo",
		ProviderID: "forgejo-1",
		IsAdmin:    sql.NullInt64{},
	})
	require.NoError(t, err)

	userService := NewUserService(db.GetQueries())
	provider := &UserInfo{ID: "gitlab-1", Email: "ann.smith@corp.example", Name: "Ann"}
	account, err := userService.GetOrCreateUser(ctx, provider, "gitlab")
	require.NoError(t, err)

	err = userService.EnsureTeamMember(ctx, account, provider, true)
	require.Error(t, err,
		"the sign-in must be refused rather than answered with a second member row")
	require.ErrorIs(t, err, ErrAccountAddressConflict,
		"the callback tells the colleague why, so the refusal needs a name")

	members, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	require.Len(t, members, 1, "one person must not be on the rota twice")
}

// TestEnsureTeamMember_ASignInCannotTakeAMemberByDisplayName pins
// that a display name never moves an address.
//
// The name in the provider's profile is text the person sets
// themselves. A colleague who signed in with the display name "Ann"
// had their account moved onto ann@corp.example — the real Ann's
// address — which locked Ann out of the app and, once an admin
// approved the pending account, handed the colleague Ann's leave, her
// WFH quota and her duty on the rota.
//
// The sign-in is now refused instead, and nothing on disk moves.
func TestEnsureTeamMember_ASignInCannotTakeAMemberByDisplayName(t *testing.T) {
	db := setupTestDB(t)
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Ann", "ann@corp.example", nil)
	require.NoError(t, err)

	// The colleague is an ACTIVE account already: the takeover needed
	// no admin approval, so it was silent.
	_, err = db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "colleague-1",
		Email:      "bob@corp.example",
		Name:       "Bob",
		Provider:   "forgejo",
		ProviderID: "forgejo-bob",
		IsAdmin:    sql.NullInt64{},
	})
	require.NoError(t, err)

	userService := NewUserService(db.GetQueries())
	provider := &UserInfo{ID: "forgejo-bob", Email: "bob@corp.example", Name: "Ann"}
	account, err := userService.GetOrCreateUser(ctx, provider, "forgejo")
	require.NoError(t, err)

	err = userService.EnsureTeamMember(ctx, account, provider, true)
	require.Error(t, err, "a display name must not take a member")
	require.ErrorIs(t, err, ErrAccountAddressConflict)

	// The account stays where it was: the member's address is not
	// the colleague's to take.
	stored, err := db.GetQueries().GetUserByEmail(ctx, "bob@corp.example")
	require.NoError(t, err, "the account must not have moved onto a member's address")
	assert.Equal(t, account.ID, stored.ID)

	// And the member's address is still free, so the real Ann is not
	// locked out.
	annProvider := &UserInfo{ID: "provider-2", Email: "ann@corp.example", Name: "Ann"}
	annAccount, err := userService.GetOrCreateUser(ctx, annProvider, "forgejo")
	require.NoError(t, err, "the colleague must still be able to sign in")
	require.NoError(t, userService.EnsureTeamMember(ctx, annAccount, annProvider, true))

	// The member row on file is still the colleague's: one person,
	// one row.
	member, err := db.GetMemberByEmail(ctx, "ann@corp.example")
	require.NoError(t, err)
	assert.Equal(t, memberID, member.ID)
}

// TestEnsureTeamMember_AnotherDomainIsRefusedToo pins that the
// refusal does not depend on the address' domain.
//
// The old rule only refused a sign-in from another domain, because
// the adoption was there to carry a colleague whose mailbox had moved.
// The adoption is gone: no domain check decides who a member is, so
// the sign-in from another domain is refused the same way.
func TestEnsureTeamMember_AnotherDomainIsRefusedToo(t *testing.T) {
	db := setupTestDB(t)
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")

	ctx := context.Background()
	_, err := db.AddTeamMember(ctx, "Ann", "ann@corp.example", nil)
	require.NoError(t, err)

	userService := NewUserService(db.GetQueries())
	provider := &UserInfo{ID: "provider-1", Email: "attacker@evil.example", Name: "Ann"}
	account, err := userService.GetOrCreateUser(ctx, provider, "forgejo")
	require.NoError(t, err)

	err = userService.EnsureTeamMember(ctx, account, provider, true)
	require.ErrorIs(t, err, ErrAccountAddressConflict)

	// The account stays where it was.
	stored, err := db.GetQueries().GetUserByEmail(ctx, "attacker@evil.example")
	require.NoError(t, err, "the account must not have moved onto a member's address")
	assert.Equal(t, account.ID, stored.ID)

	members, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	require.Len(t, members, 1, "the sign-in must not put a second Ann on the rota")
}

// TestEnsureTeamMember_TwoMembersWithTheSameNameAreRefused pins that
// an ambiguous name is refused too.
//
// Two colleagues carry the same display name, so the name says
// nothing about which of them is signing in. The sign-in is refused:
// an admin puts the address on the team page.
func TestEnsureTeamMember_TwoMembersWithTheSameNameAreRefused(t *testing.T) {
	db := setupTestDB(t)
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")

	ctx := context.Background()
	_, err := db.AddTeamMember(ctx, "Alex", "alex.one@corp.example", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Alex", "alex.two@corp.example", nil)
	require.NoError(t, err)

	userService := NewUserService(db.GetQueries())
	provider := &UserInfo{ID: "provider-1", Email: "alex.three@corp.example", Name: "Alex"}
	account, err := userService.GetOrCreateUser(ctx, provider, "forgejo")
	require.NoError(t, err)

	err = userService.EnsureTeamMember(ctx, account, provider, true)
	require.ErrorIs(t, err, ErrAccountAddressConflict)

	// The account stays where it was, and the two members keep their
	// own rows.
	stored, err := db.GetQueries().GetUserByEmail(ctx, "alex.three@corp.example")
	require.NoError(t, err, "the account must not have moved onto a member's address")
	assert.Equal(t, account.ID, stored.ID)

	members, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	require.Len(t, members, 2, "the sign-in must not add a third row")
}

// TestEnsureTeamMember_ADifferentNameGetsItsOwnRow pins that a
// sign-in whose name matches nothing on file gets a row of its own.
func TestEnsureTeamMember_ADifferentNameGetsItsOwnRow(t *testing.T) {
	db := setupTestDB(t)
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")

	ctx := context.Background()
	_, err := db.AddTeamMember(ctx, "Ann", "ann@corp.example", nil)
	require.NoError(t, err)

	userService := NewUserService(db.GetQueries())
	provider := &UserInfo{ID: "provider-1", Email: "someone@corp.example", Name: "Someone"}
	account, err := userService.GetOrCreateUser(ctx, provider, "forgejo")
	require.NoError(t, err)
	require.NoError(t, userService.EnsureTeamMember(ctx, account, provider, true))

	members, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	require.Len(t, members, 2)

	// The new member row carries the sign-in's address.
	newMember, err := db.GetMemberByEmail(ctx, "someone@corp.example")
	require.NoError(t, err)
	assert.Equal(t, "Someone", newMember.Name)
}
