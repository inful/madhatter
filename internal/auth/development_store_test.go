package auth

import (
	"context"
	"testing"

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
