package database

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPing_AnswersWhileTheDatabaseIsOpen pins the readiness probe's
// question: it answers on a live database, and it fails once the
// database is closed — a closed database is what the probe sees when
// the volume under it has gone away.
func TestPing_AnswersWhileTheDatabaseIsOpen(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	require.NoError(t, db.Ping(ctx), "a live database must answer the ping")

	require.NoError(t, db.Close())
	require.Error(t, db.Ping(ctx), "a closed database must not answer the ping")
}
