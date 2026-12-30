package auth

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEnsureTeamMember_ASignInKeepsTheAddressTheProviderReported
// pins that a sign-in never rewrites an address.
//
// The adoption used to move the account onto the member's address, so
// the admin's pending list showed the same name AND the same address
// as the active member above it: a verbatim duplicate, with nothing to
// tell the admin that the sign-up is not that colleague. The address
// the provider reported is the one piece of evidence there was, and
// it is kept.
//
// The sign-in is refused now, so the account keeps its own address and
// the member row keeps its own.
func TestEnsureTeamMember_ASignInKeepsTheAddressTheProviderReported(t *testing.T) {
	db := setupTestDB(t)
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")

	ctx := context.Background()
	_, err := db.AddTeamMember(ctx, "Ann", "ann@corp.example", nil)
	require.NoError(t, err)

	userService := NewUserService(db.GetQueries())
	provider := &UserInfo{ID: "provider-1", Email: "ann.smith@corp.example", Name: "Ann"}
	account, err := userService.GetOrCreateUser(ctx, provider, "forgejo")
	require.NoError(t, err)

	err = userService.EnsureTeamMember(ctx, account, provider, true)
	require.ErrorIs(t, err, ErrAccountAddressConflict)

	// The account stays on the address the provider reported.
	stored, err := db.GetQueries().GetUserByEmail(ctx, "ann.smith@corp.example")
	require.NoError(t, err)
	assert.Equal(t, account.ID, stored.ID)
	assert.False(t, stored.OriginalEmail.Valid,
		"the address never moved, so there is no earlier address to keep")

	// And the member row keeps its own address.
	member, err := db.GetMemberByEmail(ctx, "ann@corp.example")
	require.NoError(t, err)
	assert.Equal(t, "ann@corp.example", member.Email)
}
