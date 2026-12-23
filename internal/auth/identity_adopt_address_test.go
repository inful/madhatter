package auth

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEnsureTeamMember_AdoptionKeepsTheAddressTheProviderReported
// pins that the adoption keeps the address the identity provider
// reported.
//
// The adoption moves the account onto the member's address, so the
// admin's pending list showed the same name AND the same address as
// the active member above it: a verbatim duplicate, with nothing to
// tell the admin that the sign-up is not that colleague. The address
// the provider reported is the one piece of evidence there was, and it
// is kept.
func TestEnsureTeamMember_AdoptionKeepsTheAddressTheProviderReported(t *testing.T) {
	db := setupTestDB(t)
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")

	ctx := context.Background()
	_, err := db.AddTeamMember(ctx, "Ann", "ann@corp.example", nil)
	require.NoError(t, err)

	userService := NewUserService(db.GetQueries())
	provider := &UserInfo{ID: "provider-1", Email: "ann.smith@corp.example", Name: "Ann"}
	account, err := userService.GetOrCreateUser(ctx, provider, "forgejo")
	require.NoError(t, err)
	require.NoError(t, userService.EnsureTeamMember(ctx, account, provider, true))

	stored, err := db.GetQueries().GetUserByEmail(ctx, "ann@corp.example")
	require.NoError(t, err)
	assert.Equal(t, "ann.smith@corp.example", stored.OriginalEmail.String,
		"the address the provider reported must be kept: it is what tells the admin the sign-up is not that colleague")
}
