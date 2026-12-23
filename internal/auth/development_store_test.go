package auth

import (
	"context"
	"database/sql"
	"testing"

	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDevelopmentUserStore_ResolveDefaultUser_CreatesIt pins the
// promise the development login page makes: "If no users exist yet, a
// default dev@example.com admin is used".
//
// A fresh database has no such user, so resolving the default has to
// create it — with the same "first user becomes admin" rule the
// OAuth path uses. Before the fix the resolution failed with "sql: no
// rows in result set", the callback answered 502, and the operator
// was locked out of a fresh development install.
func TestDevelopmentUserStore_ResolveDefaultUser_CreatesIt(t *testing.T) {
	db := setupTestDB(t)
	store := NewDevelopmentUserStore(db.GetQueries())
	ctx := context.Background()

	user, err := store.Resolve(ctx, DefaultDevelopmentUserEmail)
	require.NoError(t, err, "the default development user must resolve on an empty database")
	assert.Equal(t, DefaultDevelopmentUserEmail, user.Email)
	assert.Equal(t, DefaultDevelopmentUserName, user.Name)
	assert.NotEmpty(t, user.ID)

	// The row exists, and the first user of an empty database
	// bootstraps as an active admin.
	row, err := db.GetQueries().GetUserByEmail(ctx, DefaultDevelopmentUserEmail)
	require.NoError(t, err)
	assert.Equal(t, int64(1), row.IsActive.Int64, "the default user must be able to log in")
	assert.Equal(t, int64(1), row.IsAdmin.Int64, "the first user of an empty database is the admin")
}

// TestDevelopmentUserStore_ResolveDefaultUser_IsIdempotent pins that
// resolving the default a second time returns the same user, not a
// second one.
func TestDevelopmentUserStore_ResolveDefaultUser_IsIdempotent(t *testing.T) {
	db := setupTestDB(t)
	store := NewDevelopmentUserStore(db.GetQueries())
	ctx := context.Background()

	first, err := store.Resolve(ctx, DefaultDevelopmentUserEmail)
	require.NoError(t, err)

	second, err := store.Resolve(ctx, DefaultDevelopmentUserEmail)
	require.NoError(t, err)
	assert.Equal(t, first.ID, second.ID, "the second resolution must return the same user")

	users, err := db.GetQueries().ListUsers(ctx)
	require.NoError(t, err)
	assert.Len(t, users, 1, "the default user must be created exactly once")
}

// TestDevelopmentUserStore_ListAndResolveAgree pins that the user the
// development login page offers can actually log in: with an empty
// database the list is empty, the page falls back to the default, and
// resolving the default creates it.
func TestDevelopmentUserStore_ListAndResolveAgree(t *testing.T) {
	db := setupTestDB(t)
	store := NewDevelopmentUserStore(db.GetQueries())
	provider := NewFakeProviderWithUserStore(ProviderConfig{}, store.Resolve, store.List)
	ctx := context.Background()

	offered, err := provider.ListDevelopmentUsers(ctx)
	require.NoError(t, err)
	require.Len(t, offered, 1, "the page must offer the default user on an empty database")
	assert.Equal(t, DefaultDevelopmentUserEmail, offered[0].Key)

	info, err := store.Resolve(ctx, offered[0].Key)
	require.NoError(t, err, "the offered user must be able to log in")
	assert.Equal(t, offered[0].Email, info.Email)
}

// TestDevelopmentUserStore_ResolveUnknownUser_Fails pins that the
// store does not invent users: only the default development user is
// created on the spot.
func TestDevelopmentUserStore_ResolveUnknownUser_Fails(t *testing.T) {
	db := setupTestDB(t)
	store := NewDevelopmentUserStore(db.GetQueries())

	_, err := store.Resolve(context.Background(), "nobody@example.com")
	require.Error(t, err, "an unknown selection must not be resolved")
}

// TestDevelopmentUserStore_Resolve_TrimsTheKey pins that the
// selection is looked up trimmed. The lookup used the raw key, so a
// selection with whitespace missed the row and fell into the
// default-user branch instead of resolving the user that was picked.
func TestDevelopmentUserStore_Resolve_TrimsTheKey(t *testing.T) {
	db := setupTestDB(t)
	store := NewDevelopmentUserStore(db.GetQueries())
	ctx := context.Background()

	_, err := db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "selected-user",
		Email:      "selected@example.com",
		Name:       "Selected",
		Provider:   FakeProviderName,
		ProviderID: "selected-user",
		IsAdmin:    sql.NullInt64{Int64: 0, Valid: true},
	})
	require.NoError(t, err)

	info, err := store.Resolve(ctx, "  selected@example.com  ")
	require.NoError(t, err, "the trimmed selection must resolve the selected user")
	assert.Equal(t, "selected@example.com", info.Email)
	assert.Equal(t, "selected-user", info.ID)
}

// TestDevelopmentUserStore_Resolve_DeactivatedDefaultIsNotReactivated
// pins that a default development user an admin deactivated stays
// deactivated.
//
// The lookup used the untrimmed key, so a selection with whitespace
// missed the row and fell into the default branch — which activated
// the row again. The reactivated default could log straight back in,
// and CreateUserAsFirstAdmin could make it an admin on top of that.
func TestDevelopmentUserStore_Resolve_DeactivatedDefaultIsNotReactivated(t *testing.T) {
	db := setupTestDB(t)
	store := NewDevelopmentUserStore(db.GetQueries())
	ctx := context.Background()

	created, err := db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "default-user",
		Email:      DefaultDevelopmentUserEmail,
		Name:       DefaultDevelopmentUserName,
		Provider:   FakeProviderName,
		ProviderID: "default-user",
		IsAdmin:    sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)
	// Another admin, so the deactivation is not the last one.
	_, err = db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "second-admin",
		Email:      "second-admin@example.com",
		Name:       "Second Admin",
		Provider:   FakeProviderName,
		ProviderID: "second-admin",
		IsAdmin:    sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)
	_, err = db.GetQueries().DeactivateUserUnlessLastAdmin(ctx, created.ID)
	require.NoError(t, err)

	info, err := store.Resolve(ctx, " "+DefaultDevelopmentUserEmail+" ")
	require.NoError(t, err, "the deactivated default user must still resolve")
	assert.Equal(t, DefaultDevelopmentUserEmail, info.Email)

	row, err := db.GetQueries().GetUserByEmail(ctx, DefaultDevelopmentUserEmail)
	require.NoError(t, err)
	assert.Equal(t, int64(0), row.IsActive.Int64,
		"a deactivated default user must not be activated again")
	assert.True(t, row.DeactivatedAt.Valid, "the audit trail must survive")
}
