package cmd

import (
	"context"
	"database/sql"
	"testing"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// schemaVersionOf reads the applied migration version of the
// database at dbPath.
func schemaVersionOf(t *testing.T, dbPath string) uint {
	t.Helper()
	sqlDB, err := sql.Open("sqlite3", dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	status, err := database.GetMigrationStatus(context.Background(), sqlDB)
	require.NoError(t, err)
	return status.Version
}

// TestOpenCommandDatabase_OnlyServeMigrates pins the rule that only
// the server advances the schema.
//
// A command that migrated would break a running server: the old
// binary's queries then fail ("no such column: ...") and every leave
// page 500s until the server restarts. It would also race the
// server's own migration, leaving the schema dirty.
func TestOpenCommandDatabase_OnlyServeMigrates(t *testing.T) {
	// A database stuck at an older version: 9 migrations are
	// pending.
	dbPath := setupMigrateStatusTestDB(t, 25)

	// A read-only command must leave the schema alone.
	db, err := openCommandDatabase(dbPath, "team list")
	require.NoError(t, err)
	require.NoError(t, db.Close())

	assert.Equal(t, uint(25), schemaVersionOf(t, dbPath),
		"a CLI command must not advance the schema")

	// The server does advance it.
	serverDB, err := openCommandDatabase(dbPath, "serve")
	require.NoError(t, err)
	require.NoError(t, serverDB.Close())

	assert.Greater(t, schemaVersionOf(t, dbPath), uint(25),
		"the server must apply the pending migrations")
}

// TestOpenCommandDatabase_DirtySchemaDoesNotBlockCommands pins that
// a dirty schema does not stop the read-only commands: the operator
// has to be able to inspect the database that is in a bad state.
func TestOpenCommandDatabase_DirtySchemaDoesNotBlockCommands(t *testing.T) {
	dbPath := setupMigrateStatusTestDB(t, 25)

	// Flip the dirty flag to simulate a half-applied migration.
	sqlDB, err := sql.Open("sqlite3", dbPath)
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(context.Background(),
		"UPDATE schema_migrations SET dirty = 1")
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	db, err := openCommandDatabase(dbPath, "leave list")
	require.NoError(t, err, "a dirty schema must not stop a read-only command")
	require.NoError(t, db.Close())
}
