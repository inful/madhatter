package database

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMigrationChain_DownOfTheLastMigrations pins that the down path
// of the last seven migrations runs.
//
// The chain test rolls back to 25, 21, 12, 6 and 2, so the down
// migrations of 000036-000042 were never executed by any test: a
// broken one would have shipped unnoticed. Nothing in production
// rolls back any more, so the cost of the gap is small — but the
// down path is cheap to pin, and a down migration that cannot run is
// a down migration nobody can use.
func TestMigrationChain_DownOfTheLastMigrations(t *testing.T) {
	db := openChainDB(t)
	ctx := context.Background()

	// The newest schema.
	require.NoError(t, MigrateToVersion(db, 42))

	// Back to the version before the last seven migrations.
	require.NoError(t, MigrateToVersion(db, 35))

	version, dirty, err := GetMigrationVersion(ctx, db)
	require.NoError(t, err)
	assert.Equal(t, uint(35), version, "the rollback must land on 35")
	assert.False(t, dirty, "a rollback must not leave the schema dirty")

	// The last migrations are undone: the table 000036 dropped is
	// gone, the columns 000039 and 000040 dropped are gone, and the
	// table 000041 dropped is back (its down-migration creates it
	// again, empty).
	for _, table := range []string{"significant_dates"} {
		var count int
		require.NoError(t, db.QueryRowContext(ctx,
			"SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&count))
		assert.Equal(t, 0, count, "%s must be gone after the rollback", table)
	}

	for _, column := range []struct{ table, name string }{
		{"leave_records", "filed_by"},
	} {
		var count int
		require.NoError(t, db.QueryRowContext(ctx,
			"SELECT count(*) FROM pragma_table_info(?) WHERE name = ?", column.table, column.name).Scan(&count))
		assert.Equal(t, 0, count, "%s.%s must be gone after the rollback", column.table, column.name)
	}

	for _, table := range []string{"oauth_tokens"} {
		var count int
		require.NoError(t, db.QueryRowContext(ctx,
			"SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&count))
		assert.Equal(t, 1, count, "%s must be back after the rollback", table)
	}

	for _, column := range []struct{ table, name string }{
		{"team_members", "is_permanent_wfh"},
	} {
		var count int
		require.NoError(t, db.QueryRowContext(ctx,
			"SELECT count(*) FROM pragma_table_info(?) WHERE name = ?", column.table, column.name).Scan(&count))
		assert.Equal(t, 1, count, "%s.%s must exist after the rollback", column.table, column.name)
	}

	// And the way forward again: the up path still runs.
	require.NoError(t, MigrateToVersion(db, 42))
	version, dirty, err = GetMigrationVersion(ctx, db)
	require.NoError(t, err)
	assert.Equal(t, uint(42), version)
	assert.False(t, dirty)
}
