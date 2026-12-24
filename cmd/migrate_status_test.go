package cmd

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupMigrateStatusTestDB creates a fresh sqlite file at the
// returned temp path and applies migrations up to targetVersion.
// When targetVersion is 0 the file is created but no migrations
// are applied, which is the "fresh empty database" fixture.
//
// Mirrors setupSwapTestDB (cmd/swap_reconcile_test.go) so the test
// stays decoupled from the binary's working directory.
func setupMigrateStatusTestDB(t *testing.T, targetVersion uint) string {
	t.Helper()

	_, filename, _, ok := runtime.Caller(0)
	require.True(t, ok)
	migrationsDir := filepath.Join(
		filepath.Clean(filepath.Join(filepath.Dir(filename), "..")),
		"migrations",
	)
	t.Setenv("MIGRATIONS_PATH", migrationsDir)

	dbPath := filepath.Join(t.TempDir(), "test.db")

	sqlDB, err := sql.Open("sqlite3", dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	// Match the production open-time PRAGMA so the test exercises
	// the same setup the binary does. foreign_keys matters as soon
	// as the schema_migrations table has foreign-keyed neighbors;
	// applying it on the empty path is a no-op but consistent.
	_, err = sqlDB.ExecContext(context.Background(), "PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	if targetVersion == 0 {
		return dbPath
	}

	require.NoError(t, advanceSchemaTo(t, sqlDB, targetVersion))
	return dbPath
}

// advanceSchemaTo brings the on-disk schema at sqlDB up to
// targetVersion. The helper applies every migration on disk and
// then calls MigrateToVersion so a target equal to the latest
// version is a no-op rather than an off-by-one crash. Used by
// the migrate-status tests to fixture a partially-applied schema.
func advanceSchemaTo(t *testing.T, sqlDB *sql.DB, targetVersion uint) error {
	t.Helper()
	if err := database.RunMigrations(sqlDB); err != nil {
		return err
	}
	return database.MigrateToVersion(sqlDB, targetVersion)
}

// TestRunMigrateStatus_FreshDatabase pins the "I just created the
// DB, no migrations have run" report shape. GetMigrationStatus's
// documented behavior is to create the schema_migrations table
// implicitly on first inspection — version reports as 0 with
// applied=true. The migrate-status output must reflect that,
// not invent a fake higher version.
func TestRunMigrateStatus_FreshDatabase(t *testing.T) {
	dbPath := setupMigrateStatusTestDB(t, 0)

	report, err := runMigrateStatus(context.Background(), dbPath)
	require.NoError(t, err)

	assert.Contains(t, report, "Applied version: 0")
	assert.Contains(t, report, "Dirty:           false")
	assert.Contains(t, report, "Latest known:    43", "the binary carries 43 migrations")
	assert.Contains(t, report, "Pending:         43")
}

// TestRunMigrateStatus_AtVersion pins the partial-application
// case. With the DB at version 25 and the project shipping 32
// migrations, the operator should see "Pending: 8" so they know
// to restart the service for auto-apply.
func TestRunMigrateStatus_AtVersion(t *testing.T) {
	dbPath := setupMigrateStatusTestDB(t, 25)

	report, err := runMigrateStatus(context.Background(), dbPath)
	require.NoError(t, err)

	assert.Contains(t, report, "Applied version: 25")
	assert.Contains(t, report, "Dirty:           false")
	assert.Contains(t, report, "Latest known:    43")
	assert.Contains(t, report, "Pending:         18", "18 migrations sit ahead of 25: 26 to 43 — but only when 25 is not on disk")
}

// TestRunMigrateStatus_Dirty pins the "operator must intervene
// before further migrations can run" case. The output must
// include a warning with the recovery SQL so the operator does
// not have to dig through docs to find the right command.
func TestRunMigrateStatus_Dirty(t *testing.T) {
	dbPath := setupMigrateStatusTestDB(t, 25)

	// Flip the dirty flag to simulate a half-applied migration.
	sqlDB, err := sql.Open("sqlite3", dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	_, err = sqlDB.ExecContext(context.Background(),
		"UPDATE schema_migrations SET dirty = 1")
	require.NoError(t, err)

	report, err := runMigrateStatus(context.Background(), dbPath)
	require.NoError(t, err)

	assert.Contains(t, report, "Applied version: 25")
	assert.Contains(t, report, "Dirty:           true")
	assert.Contains(t, report, "WARNING", "dirty output must include the recovery warning")
	assert.Contains(t, report, "UPDATE schema_migrations SET dirty = 0",
		"operator-facing warning must include the recovery SQL")
}

// TestRunMigrateStatus_DoesNotWriteToTheDatabase pins the read-only
// promise of the command the README calls read-only.
//
// Reading the migration version through golang-migrate created the
// schema_migrations table on the database it inspected, so
// "migrate status" wrote to the live database — and on a database
// another writer had locked, it failed with "database is locked"
// after having written anyway.
func TestRunMigrateStatus_DoesNotWriteToTheDatabase(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "fresh.db")

	report, err := runMigrateStatus(context.Background(), dbPath)
	require.NoError(t, err)
	assert.Contains(t, report, "Applied version: 0")

	sqlDB, err := sql.Open("sqlite3", dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	var count int
	require.NoError(t, sqlDB.QueryRowContext(
		context.Background(),
		"SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'",
	).Scan(&count))
	assert.Equal(t, 0, count,
		"migrate status must not create the schema_migrations table")
}

// TestRunMigrateStatus_FallsBackToEmbeddedMigrations pins the
// release-tarball case. The tarball ships the binary alone: there is
// no migrations/ directory next to it, and the migrations travel
// inside the binary. The report must count against the embedded set
// — "Pending: 0" on a database that is many migrations behind is the
// answer that sends the operator away from the problem.
func TestRunMigrateStatus_FallsBackToEmbeddedMigrations(t *testing.T) {
	// An empty migrations directory: the same "no migration files on
	// disk" signal a tarball install gives.
	t.Setenv("MIGRATIONS_PATH", t.TempDir())

	dbPath := filepath.Join(t.TempDir(), "test.db")

	report, err := runMigrateStatus(context.Background(), dbPath)
	require.NoError(t, err)

	// The count is read from the embedded set rather than pinned to
	// a number: every migration added to the repo would otherwise
	// break this test.
	embedded, err := database.EmbeddedMigrationVersions()
	require.NoError(t, err)
	require.NotEmpty(t, embedded)
	want := fmt.Sprintf("Latest known:    %d", embedded[len(embedded)-1])

	assert.Contains(t, report, want,
		"the embedded migration set must be reported")
	assert.Contains(t, report, fmt.Sprintf("Pending:         %d", len(embedded)),
		"a fresh database is as many migrations behind the embedded set")
	assert.Contains(t, report, "embedded in the binary",
		"the report must say where the migration set came from")
	assert.Contains(t, report, "inside the binary",
		"the report must say plainly that the tarball carries its migrations")
}

// TestRunMigrateStatus_BadPath pins the error path when the user
// points at a path that the driver refuses to open. A bare
// "not exists" path is lazy-opened by sqlite3, so we deliberately
// point at a directory: sql.Open surfaces the "not a database"
// error during GetMigrationStatus. The CLI maps this to exit 1.
// TestRunMigrateStatus_DoesNotCreateTheDatabase pins that the command
// leaves no file behind.
//
// The command says it never writes to the database, but opening a
// path that does not exist creates it: `migrate status` in an empty
// directory left a 0-byte database there, and the server would then
// open that empty file instead of the live one.
func TestRunMigrateStatus_DoesNotCreateTheDatabase(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "not-there.db")

	report, err := runMigrateStatus(context.Background(), missing)
	require.NoError(t, err)
	assert.Contains(t, report, "no database file yet",
		"the operator must be told there is no database")

	_, statErr := os.Stat(missing)
	assert.True(t, os.IsNotExist(statErr),
		"the command must not create the database file")
}

func TestRunMigrateStatus_BadPath(t *testing.T) {
	// A directory is a valid path that sqlite3 cannot use as a
	// database file. t.TempDir() never errors and cleans up after
	// the test, satisfying the t.Chdir helper on the lint side.
	bogusPath := t.TempDir()

	_, err := runMigrateStatus(context.Background(), bogusPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), bogusPath,
		"error should include the path for operator triage")
}

// TestMigrateStatus_MissingDatabasePath_ReportsAFreshDatabase pins
// that the status command works on a deployment whose database file
// is not there yet.
//
// The app refuses a DATABASE_PATH that names a file that does not
// exist — it must not create an empty database at a named path — but
// this command never writes, and the documented deployment points at
// /data/support_rota.db. The operator was met with an error instead
// of the report.
func TestMigrateStatus_MissingDatabasePath_ReportsAFreshDatabase(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "not-created-yet.db")
	t.Setenv("DATABASE_PATH", missing)

	dbFile := dbPathForInspection()
	assert.Equal(t, missing, dbFile, "the command inspects the file the app opens")

	report, err := runMigrateStatus(context.Background(), dbFile)
	require.NoError(t, err, "a database that is not there yet is a fresh one")
	assert.Contains(t, report, "Applied version: 0")
	assert.Contains(t, report, "Pending:         ")

	_, statErr := os.Stat(missing)
	assert.True(t, os.IsNotExist(statErr),
		"the command must not create the database file")
}
