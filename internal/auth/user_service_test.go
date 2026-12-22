package auth

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEnsureTeamMember_PendingUserIsNotOnTheRota pins the rule the
// OAuth callback depends on: a sign-up that is waiting for an admin's
// approval must not be a team member yet.
//
// The team_members row is what the rota rotation, the presence
// snapshot and the calendar feeds read, so a pending member created
// with the default is_active = 1 puts an unapproved person straight
// onto the rota.
func TestEnsureTeamMember_PendingUserIsNotOnTheRota(t *testing.T) {
	db := setupTestDB(t)
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")

	userService := NewUserService(db.GetQueries())
	ctx := context.Background()

	account, err := userService.GetOrCreateUser(ctx, &UserInfo{
		ID:    "provider-pending",
		Email: "pending@example.com",
		Name:  "Pending Person",
	}, "forgejo")
	require.NoError(t, err)

	err = userService.EnsureTeamMember(ctx, account, &UserInfo{
		ID:    "provider-pending",
		Email: "pending@example.com",
		Name:  "Pending Person",
	}, false)
	require.NoError(t, err)

	member, err := db.GetMemberByEmail(ctx, "pending@example.com")
	require.NoError(t, err, "the pending user still gets a team member row — the admin sees it on the team page")
	assert.False(t, member.IsActive, "a pending member must not be active")

	active, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	assert.Empty(t, active, "a pending sign-up must not be on the rota")
}

// TestEnsureTeamMember_ActiveUserIsOnTheRota is the other half: an
// approved user is a team member, active and on the rota.
func TestEnsureTeamMember_ActiveUserIsOnTheRota(t *testing.T) {
	db := setupTestDB(t)
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")

	userService := NewUserService(db.GetQueries())
	ctx := context.Background()

	account, err := userService.GetOrCreateUser(ctx, &UserInfo{
		ID:    "provider-active",
		Email: "active@example.com",
		Name:  "Active Person",
	}, "forgejo")
	require.NoError(t, err)

	err = userService.EnsureTeamMember(ctx, account, &UserInfo{
		ID:    "provider-active",
		Email: "active@example.com",
		Name:  "Active Person",
	}, true)
	require.NoError(t, err)

	member, err := db.GetMemberByEmail(ctx, "active@example.com")
	require.NoError(t, err)
	assert.True(t, member.IsActive, "an approved member is active")

	active, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	assert.Len(t, active, 1, "the approved member is on the rota")
}

// TestEnsureTeamMember_PendingUserDoesNotActivateAnExistingMember
// pins the second half of the pending rule: the pending path leaves
// an existing member's activation state alone, so a pending sign-up
// cannot walk onto the rota through a member row an admin created.
func TestEnsureTeamMember_PendingUserDoesNotActivateAnExistingMember(t *testing.T) {
	db := setupTestDB(t)
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")

	userService := NewUserService(db.GetQueries())
	ctx := context.Background()

	// A deactivated member (the deny path leaves the row behind).
	_, err := db.AddTeamMember(ctx, "Denied Person", "denied@example.com", nil)
	require.NoError(t, err)
	denied, err := db.GetMemberByEmail(ctx, "denied@example.com")
	require.NoError(t, err)
	require.NoError(t, db.GetQueries().DeactivateTeamMember(ctx, denied.ID))

	account, err := userService.GetOrCreateUser(ctx, &UserInfo{
		ID:    "provider-denied",
		Email: "denied@example.com",
		Name:  "Denied Person",
	}, "forgejo")
	require.NoError(t, err)

	err = userService.EnsureTeamMember(ctx, account, &UserInfo{
		ID:    "provider-denied",
		Email: "denied@example.com",
		Name:  "Denied Person",
	}, false)
	require.NoError(t, err)

	member, err := db.GetMemberByEmail(ctx, "denied@example.com")
	require.NoError(t, err)
	assert.False(t, member.IsActive, "a pending sign-up must not reactivate a member")

	active, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	assert.Empty(t, active, "a pending sign-up must not be on the rota")
}

// TestNormalizeUserIdentity_RefusesControlCharacters pins the name
// check at the sign-up boundary.
//
// The name is the identity provider's display name, so it is text the
// provider chose. A name that carries a CRLF is a name that can forge
// an event in every calendar client's feed: the ICS SUMMARY is a
// line, and a newline inside the name ends it.
func TestNormalizeUserIdentity_RefusesControlCharacters(t *testing.T) {
	_, _, err := normalizeUserIdentity(&UserInfo{
		Email: "alice@example.com",
		Name:  "Alice\r\nBcc: attacker@example.com",
	})
	require.Error(t, err, "a name with a newline must be refused")
	assert.Contains(t, err.Error(), "control character")

	// The ordinary name goes through.
	name, email, err := normalizeUserIdentity(&UserInfo{
		Email: "alice@example.com",
		Name:  "Alice Smith",
	})
	require.NoError(t, err)
	assert.Equal(t, "Alice Smith", name)
	assert.Equal(t, "alice@example.com", email)
}
