package database

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGetAPITokenByHash_RejectsExpiredToken pins the expiry contract.
//
// The driver writes expires_at as RFC3339 with an offset while
// CURRENT_TIMESTAMP is "YYYY-MM-DD HH:MM:SS", so the previous raw
// comparison was a string compare: 'T' > ' ' in ASCII, so an expired
// token compared as "not expired" and authenticated.
func TestGetAPITokenByHash_RejectsExpiredToken(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	userID := uuid.New().String()
	_, err := db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:    userID,
		Email: "expired@example.com",
		Name:  "Expired",
	})
	require.NoError(t, err)

	const hash = "deadbeef"
	_, err = db.GetQueries().CreateAPIToken(ctx, sqlc.CreateAPITokenParams{
		ID:        uuid.New().String(),
		UserID:    userID,
		Name:      "expired",
		TokenHash: hash,
		IsActive:  sql.NullInt64{Int64: 1, Valid: true},
		ExpiresAt: sql.NullTime{Time: time.Now().Add(-2 * time.Hour), Valid: true},
	})
	require.NoError(t, err)

	_, err = db.GetQueries().GetAPITokenByHash(ctx, hash)
	require.ErrorIs(t, err, sql.ErrNoRows, "an expired token must not authenticate")

	// A token with no expiry still works.
	live := "cafebabe"
	_, err = db.GetQueries().CreateAPIToken(ctx, sqlc.CreateAPITokenParams{
		ID:        uuid.New().String(),
		UserID:    userID,
		Name:      "live",
		TokenHash: live,
		IsActive:  sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)

	got, err := db.GetQueries().GetAPITokenByHash(ctx, live)
	require.NoError(t, err)
	assert.Equal(t, "live", got.Name)
}

// TestCleanupExpiredTokens_DeletesExpiredRows pins the same fix on the
// cleanup path: with the raw string compare no expired row ever
// matched, so the delete was a no-op and expired tokens accumulated.
func TestCleanupExpiredTokens_DeletesExpiredRows(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	userID := uuid.New().String()
	_, err := db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:    userID,
		Email: "cleanup@example.com",
		Name:  "Cleanup",
	})
	require.NoError(t, err)

	expiredID := uuid.New().String()
	_, err = db.GetQueries().CreateAPIToken(ctx, sqlc.CreateAPITokenParams{
		ID:        expiredID,
		UserID:    userID,
		Name:      "expired",
		TokenHash: "hash-expired",
		IsActive:  sql.NullInt64{Int64: 1, Valid: true},
		ExpiresAt: sql.NullTime{Time: time.Now().Add(-2 * time.Hour), Valid: true},
	})
	require.NoError(t, err)

	liveID := uuid.New().String()
	_, err = db.GetQueries().CreateAPIToken(ctx, sqlc.CreateAPITokenParams{
		ID:        liveID,
		UserID:    userID,
		Name:      "live",
		TokenHash: "hash-live",
		IsActive:  sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)

	require.NoError(t, db.CleanupExpiredTokens(ctx))

	_, err = db.GetQueries().GetAPITokenByID(ctx, expiredID)
	require.ErrorIs(t, err, sql.ErrNoRows, "the expired token must be deleted")

	_, err = db.GetQueries().GetAPITokenByID(ctx, liveID)
	require.NoError(t, err, "a token without an expiry must survive")
}
