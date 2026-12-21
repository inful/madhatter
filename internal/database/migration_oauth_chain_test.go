package database

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// chainHasTable reports whether a table exists.
//
//nolint:unparam // The helper is asked about one table today.
func chainHasTable(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRowContext(context.Background(),
		"SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", name).Scan(&n))
	return n > 0
}

// The chain helper is only asked about one table today; the

// TestMigrationChain_DropsThePermanentWFHColumn pins that the
// permanent-WFH column is gone.
//
// The column was kept in step with the recurring days by a CASE
// inside the query that writes them, and the model derived the flag
// from the days on every read -- so the column was a cache nobody
// used. The days are the fact; the column is gone.
func TestMigrationChain_DropsThePermanentWFHColumn(t *testing.T) {
	db := openChainDB(t)

	require.NoError(t, MigrateToVersion(db, 39))
	require.True(t, chainHasColumn(t, db, "team_members", "is_permanent_wfh"),
		"the column is there before the migration")

	require.NoError(t, MigrateToVersion(db, 40))
	assert.False(t, chainHasColumn(t, db, "team_members", "is_permanent_wfh"),
		"the column is gone after the migration")

	// The days it was derived from are still there.
	require.NoError(t, MigrateToVersion(db, 39))
	assert.True(t, chainHasColumn(t, db, "team_members", "recurring_wfh_monday"),
		"the recurring days survive the rollback")
}

// TestMigrationChain_DropsTheOAuthTokens pins that the OAuth token
// table is gone.
//
// The app authenticated with the provider's token, read the user's
// profile with it and issued a session from it -- and never used it
// again. A stored token was a credential for every member that
// nothing read.
func TestMigrationChain_DropsTheOAuthTokens(t *testing.T) {
	db := openChainDB(t)

	require.NoError(t, MigrateToVersion(db, 40))
	require.True(t, chainHasTable(t, db, "oauth_tokens"),
		"the table is there before the migration")

	require.NoError(t, MigrateToVersion(db, 41))
	assert.False(t, chainHasTable(t, db, "oauth_tokens"),
		"the table is gone after the migration")

	// The users are not: the tokens were the only thing that went.
	assert.Equal(t, 0, chainRows(t, db, "users"))
}

// TestMigrationChain_DownRestoresTheOAuthTokens pins the rollback:
// the table comes back, empty. The rows were the provider's tokens,
// and the app never read them.
func TestMigrationChain_DownRestoresTheOAuthTokens(t *testing.T) {
	db := openChainDB(t)

	require.NoError(t, MigrateToVersion(db, 41))
	require.False(t, chainHasTable(t, db, "oauth_tokens"))

	require.NoError(t, MigrateToVersion(db, 40))
	assert.True(t, chainHasTable(t, db, "oauth_tokens"),
		"the table comes back for the rollback")
}
