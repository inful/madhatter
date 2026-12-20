package auth

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/inful/madhatter/internal/errreport"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSessionManager_CleanupErrorIsReported pins that a failed
// session cleanup reaches the error tracker: without it expired
// sessions pile up.
func TestSessionManager_CleanupErrorIsReported(t *testing.T) {
	// The SDK is initialized outside the bubble: its transport
	// goroutine must not become part of it.
	tracker, dsn := testutil.NewFakeTracker(t)
	t.Setenv("SENTRY_DSN", dsn)
	require.NoError(t, errreport.Init())
	t.Cleanup(func() {
		t.Setenv("SENTRY_DSN", "")
		require.NoError(t, errreport.Init())
	})

	db := setupTestDB(t)
	// The cleanup query fails on a closed database.
	require.NoError(t, db.Close())

	synctest.Test(t, func(t *testing.T) {
		sm := NewSessionManager(db.GetQueries(), time.Hour)
		// One tick only: the next one is an hour later, the bubble's
		// clock stops before it.
		sm.cleanupInterval = time.Hour
		sm.StartCleanup(context.Background())
		time.Sleep(time.Hour + time.Millisecond)
		synctest.Wait()
		sm.StopCleanup()
		synctest.Wait()
	})

	tracker.Flush()
	envelopes := tracker.Received()
	require.Len(t, envelopes, 1, "the failed cleanup must produce exactly one event")
	assert.Contains(t, envelopes[0], "closed",
		"the event must carry the cleanup error")
}

func TestHashToken(t *testing.T) {
	t.Run("Same Token Produces Same Hash", func(t *testing.T) {
		token := "my-session-token"
		hash1 := HashToken(token)
		hash2 := HashToken(token)

		assert.Equal(t, hash1, hash2)
		assert.NotEqual(t, token, hash1)
		assert.Len(t, hash1, 64) // SHA-256 produces 64 hex characters
	})

	t.Run("Different Tokens Produce Different Hashes", func(t *testing.T) {
		token1 := "token-1"
		token2 := "token-2"

		hash1 := HashToken(token1)
		hash2 := HashToken(token2)

		assert.NotEqual(t, hash1, hash2)
	})

	t.Run("Empty Token", func(t *testing.T) {
		hash := HashToken("")
		assert.NotEmpty(t, hash)
		assert.Len(t, hash, 64)
	})
}

func TestGenerateSecureToken(t *testing.T) {
	t.Run("Generate Token", func(t *testing.T) {
		token, err := generateSecureToken()
		require.NoError(t, err)
		assert.NotEmpty(t, token)

		// Token should be base64 encoded, so longer than 32 bytes
		assert.Greater(t, len(token), 32)
	})

	t.Run("Tokens Are Unique", func(t *testing.T) {
		token1, err := generateSecureToken()
		require.NoError(t, err)

		token2, err := generateSecureToken()
		require.NoError(t, err)

		assert.NotEqual(t, token1, token2)
	})
}

func TestGenerateStateToken(t *testing.T) {
	t.Run("Generate State Token", func(t *testing.T) {
		state, err := generateStateToken()
		require.NoError(t, err)
		assert.NotEmpty(t, state)
	})

	t.Run("State Tokens Are Unique", func(t *testing.T) {
		state1, err := generateStateToken()
		require.NoError(t, err)

		state2, err := generateStateToken()
		require.NoError(t, err)

		assert.NotEqual(t, state1, state2)
	})
}
