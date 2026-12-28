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
// holds that address. Ann signs in through GitLab: the adoption finds
// Ann by name, but the address belongs to the Forgejo account, so the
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

// TestEnsureTeamMember_ADifferentDomainIsNotAdopted pins that a
// sign-in cannot take a team member's account by carrying their
// display name.
//
// The name in the provider's profile is text the person sets
// themselves. An attacker who signs in with the display name "Ann"
// had their account moved onto ann@corp.example — the real Ann's
// address — which locked Ann out of the app and, once an admin
// approved the pending account, handed the attacker Ann's leave, her
// WFH quota and her duty on the rota.
//
// The adoption needs the provider's address to be on the member's
// domain: a colleague whose mailbox moved stays on the same domain,
// and an attacker on another one does not.
func TestEnsureTeamMember_ADifferentDomainIsNotAdopted(t *testing.T) {
	db := setupTestDB(t)
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Ann", "ann@corp.example", nil)
	require.NoError(t, err)

	userService := NewUserService(db.GetQueries())
	provider := &UserInfo{ID: "provider-1", Email: "attacker@evil.example", Name: "Ann"}
	account, err := userService.GetOrCreateUser(ctx, provider, "forgejo")
	require.NoError(t, err)
	require.NoError(t, userService.EnsureTeamMember(ctx, account, provider, true))

	// The account stays where it was: the member's address is not
	// the attacker's to take.
	stored, err := db.GetQueries().GetUserByEmail(ctx, "attacker@evil.example")
	require.NoError(t, err, "the account must not have moved onto a member's address")
	assert.Equal(t, account.ID, stored.ID)

	// The colleague is not locked out: the member's address is still
	// free, so her own sign-in finds no account on it.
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

// TestEnsureTeamMember_FirstSignInAdoptsTheMemberOnFile pins that a
// first sign-in does not put one person on the rota twice.
//
// The admin added Ann with the address the team uses. The identity
// provider reports another one, so the account was created with the
// provider's address, the member lookup by that address found
// nothing, and a SECOND member row was inserted: the rota carried two
// rows for one person, the headcount was wrong, and the member's
// leave and WFH stayed on the row nobody recognized.
//
// The member on file is the identity: the account moves onto its
// address and the member row is kept.
func TestEnsureTeamMember_FirstSignInAdoptsTheMemberOnFile(t *testing.T) {
	db := setupTestDB(t)
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Ann", "ann@corp.example", nil)
	require.NoError(t, err)

	userService := NewUserService(db.GetQueries())
	provider := &UserInfo{ID: "provider-1", Email: "ann.smith@corp.example", Name: "Ann"}
	account, err := userService.GetOrCreateUser(ctx, provider, "forgejo")
	require.NoError(t, err)
	require.NoError(t, userService.EnsureTeamMember(ctx, account, provider, true))

	// One person, one row.
	members, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	require.Len(t, members, 1, "one person must not be on the rota twice")
	assert.Equal(t, memberID, members[0].ID)

	// The account follows the member: the two share the address.
	stored, err := db.GetQueries().GetUserByEmail(ctx, "ann@corp.example")
	require.NoError(t, err, "the account must have moved onto the member's address")
	assert.Equal(t, account.ID, stored.ID)
}

// TestEnsureTeamMember_TwoMembersWithTheSameNameAreNotAdopted pins
// that a name is not enough to link two people.
//
// Two colleagues carry the same display name. A sign-in that matches
// that name must not move the account onto one of their rows: the
// new sign-up gets a row of its own, and the headcount stays right.
func TestEnsureTeamMember_TwoMembersWithTheSameNameAreNotAdopted(t *testing.T) {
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
	require.NoError(t, userService.EnsureTeamMember(ctx, account, provider, true))

	// The account stays where it was, and the two members keep their
	// own rows.
	stored, err := db.GetQueries().GetUserByEmail(ctx, "alex.three@corp.example")
	require.NoError(t, err, "the account must not have moved onto a member's address")
	assert.Equal(t, account.ID, stored.ID)

	members, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	require.Len(t, members, 3, "the sign-up gets a row of its own")
}

// TestEnsureTeamMember_DifferentNameIsNotAdopted pins that the
// adoption needs the name: a sign-in whose name matches nothing on
// file gets a row of its own.
func TestEnsureTeamMember_DifferentNameIsNotAdopted(t *testing.T) {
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
