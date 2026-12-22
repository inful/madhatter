package database

import (
	"context"
	"testing"

	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUpdateTeamMemberKeepsTheAccountInStep pins that the login
// account and the team member move together.
//
// The address is the only link between the two rows, and the
// session resolves through the account: an admin who corrected a
// member's address moved the member row alone, so the account kept
// the old address and every later session resolved to no member at
// all — "Not a team member" for leave, WFH and swaps, and an admin
// fan-out that skipped them.
func TestUpdateTeamMemberKeepsTheAccountInStep(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// The login account of that member.
	_, err = db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "user-1",
		Email:      "alice@example.com",
		Name:       "Alice",
		Provider:   "forgejo",
		ProviderID: "provider-1",
	})
	require.NoError(t, err)

	// The admin corrects the member's address.
	require.NoError(t, db.UpdateTeamMember(ctx, memberID, "Alice", "alice.new@example.com", nil))

	// The member row moved.
	member, err := db.GetMemberByID(ctx, memberID)
	require.NoError(t, err)
	assert.Equal(t, "alice.new@example.com", member.Email)

	// The account moved with it.
	user, err := db.GetQueries().GetUserByID(ctx, "user-1")
	require.NoError(t, err)
	assert.Equal(t, "alice.new@example.com", user.Email,
		"the account's address is the member's address")

	// The member's next session still resolves to that member.
	resolved, err := db.GetMemberByEmail(ctx, user.Email)
	require.NoError(t, err, "the session must still resolve to a team member")
	assert.Equal(t, memberID, resolved.ID)
}

// TestUpdateTeamMemberRefusesAnAddressAnotherAccountHolds pins that
// the member row and the account row move together or not at all.
//
// The address identifies both rows, so an address another account
// already holds cannot be taken: the member's edit is refused rather
// than half-applied, and the member row keeps the address it had.
func TestUpdateTeamMemberRefusesAnAddressAnotherAccountHolds(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	_, err = db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "user-1",
		Email:      "alice@example.com",
		Name:       "Alice",
		Provider:   "forgejo",
		ProviderID: "provider-1",
	})
	require.NoError(t, err)

	// Another account already holds the address the admin wants.
	_, err = db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "user-2",
		Email:      "bob@example.com",
		Name:       "Bob",
		Provider:   "gitlab",
		ProviderID: "provider-2",
	})
	require.NoError(t, err)

	err = db.UpdateTeamMember(ctx, memberID, "Alice", "bob@example.com", nil)
	require.ErrorIs(t, err, ErrAccountExists,
		"an address another account holds cannot be taken, and the caller is told which table is in the way")

	// The member row did not move.
	member, err := db.GetMemberByID(ctx, memberID)
	require.NoError(t, err)
	assert.Equal(t, "alice@example.com", member.Email)
}
