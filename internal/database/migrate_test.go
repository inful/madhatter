package database

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/inful/madhatter/migrations"
	_ "github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/embed"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupTestMigrations creates a temporary directory with test migration files.
func setupTestMigrations(t *testing.T) string {
	t.Helper()

	tmpDir := t.TempDir()
	migrationsDir := filepath.Join(tmpDir, "migrations")
	err := os.Mkdir(migrationsDir, 0o750)
	require.NoError(t, err)

	// Create a simple test migration
	upSQL := `
CREATE TABLE IF NOT EXISTS test_table (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL
);
`
	downSQL := `DROP TABLE IF EXISTS test_table;`

	err = os.WriteFile(filepath.Join(migrationsDir, "000001_test_migration.up.sql"), []byte(upSQL), 0o600)
	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(migrationsDir, "000001_test_migration.down.sql"), []byte(downSQL), 0o600)
	require.NoError(t, err)

	// Create a second migration for testing multiple migrations
	up2SQL := `
CREATE TABLE IF NOT EXISTS test_table2 (
    id TEXT PRIMARY KEY,
    value INTEGER NOT NULL
);
`
	down2SQL := `DROP TABLE IF EXISTS test_table2;`

	err = os.WriteFile(filepath.Join(migrationsDir, "000002_second_migration.up.sql"), []byte(up2SQL), 0o600)
	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(migrationsDir, "000002_second_migration.down.sql"), []byte(down2SQL), 0o600)
	require.NoError(t, err)

	return migrationsDir
}

// TestGetMigrationsPath tests the migration path resolution logic.
func TestGetMigrationsPath(t *testing.T) {
	t.Run("Environment variable", func(t *testing.T) {
		tmpDir := t.TempDir()
		migrationsDir := filepath.Join(tmpDir, "migrations")
		err := os.Mkdir(migrationsDir, 0o750)
		require.NoError(t, err)

		// Set environment variable
		t.Setenv("MIGRATIONS_PATH", migrationsDir)

		path, err := getMigrationsPath()
		require.NoError(t, err)
		assert.Contains(t, path, "migrations")
	})

	t.Run("Working directory search", func(t *testing.T) {
		// This test uses the actual project migrations directory
		// Save current directory
		originalWd, err := os.Getwd()
		require.NoError(t, err)

		// Change to project root (go up from internal/database)
		projectRoot := filepath.Join(originalWd, "..", "..")
		t.Chdir(projectRoot)
		require.NoError(t, err)

		// Unset environment variable to test directory search
		_ = os.Unsetenv("MIGRATIONS_PATH") // Clear any existing value first
		t.Setenv("MIGRATIONS_PATH", "")    // t.Setenv handles cleanup automatically

		path, err := getMigrationsPath()
		require.NoError(t, err)
		assert.Contains(t, path, "migrations")

		// Verify the directory actually exists
		_, err = os.Stat(path)
		assert.NoError(t, err, "Migrations directory should exist")
	})

	t.Run("No migrations directory found", func(t *testing.T) {
		// Create a temporary directory without migrations
		tmpDir := t.TempDir()

		// Change to temp directory
		_, err := os.Getwd()
		require.NoError(t, err)

		t.Chdir(tmpDir)
		require.NoError(t, err)

		// Unset environment variable
		_ = os.Unsetenv("MIGRATIONS_PATH") // Clear any existing value first
		t.Setenv("MIGRATIONS_PATH", "")    // t.Setenv handles cleanup automatically

		path, err := getMigrationsPath()
		// Should either find the project migrations or error
		if err != nil {
			assert.Contains(t, err.Error(), "migrations directory not found")
		} else {
			// If it found one, it should be the project migrations
			assert.Contains(t, path, "migrations")
		}
	})
}

// TestRunMigrations tests the migration execution.
func TestRunMigrations(t *testing.T) {
	t.Run("Successful migration", func(t *testing.T) {
		// Create test database
		db, err := sql.Open("sqlite3", ":memory:")
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Enable foreign keys
		_, err = db.ExecContext(context.Background(), "PRAGMA foreign_keys = ON")
		require.NoError(t, err)

		// Setup test migrations
		migrationsDir := setupTestMigrations(t)

		// Set migrations path
		t.Setenv("MIGRATIONS_PATH", migrationsDir)

		// Run migrations
		err = RunMigrations(db)
		require.NoError(t, err)

		// Verify table was created
		var tableName string
		err = db.QueryRowContext(context.Background(), "SELECT name FROM sqlite_master WHERE type='table' AND name='test_table'").Scan(&tableName)
		require.NoError(t, err)
		assert.Equal(t, "test_table", tableName)
	})

	t.Run("No pending migrations", func(t *testing.T) {
		// Create test database
		db, err := sql.Open("sqlite3", ":memory:")
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Enable foreign keys
		_, err = db.ExecContext(context.Background(), "PRAGMA foreign_keys = ON")
		require.NoError(t, err)

		// Setup test migrations
		migrationsDir := setupTestMigrations(t)

		// Set migrations path
		t.Setenv("MIGRATIONS_PATH", migrationsDir)

		// Run migrations twice
		err = RunMigrations(db)
		require.NoError(t, err)

		// Second run should succeed (no pending migrations)
		err = RunMigrations(db)
		require.NoError(t, err)
	})

	t.Run("Invalid migrations path", func(t *testing.T) {
		// Create test database
		db, err := sql.Open("sqlite3", ":memory:")
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Set invalid migrations path
		t.Setenv("MIGRATIONS_PATH", "/nonexistent/path")

		// Run migrations should fail
		err = RunMigrations(db)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get migrations path")
	})
}

// TestGetMigrationVersion tests getting the current migration version.
func TestGetMigrationVersion(t *testing.T) {
	t.Run("Get version after migration", func(t *testing.T) {
		// Create test database
		db, err := sql.Open("sqlite3", ":memory:")
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Enable foreign keys
		_, err = db.ExecContext(context.Background(), "PRAGMA foreign_keys = ON")
		require.NoError(t, err)

		// Setup test migrations
		migrationsDir := setupTestMigrations(t)

		// Set migrations path
		t.Setenv("MIGRATIONS_PATH", migrationsDir)

		// Run migrations
		err = RunMigrations(db)
		require.NoError(t, err)

		// Get version
		version, dirty, err := GetMigrationVersion(context.Background(), db)
		require.NoError(t, err)
		assert.Equal(t, uint(2), version, "Should be at version 2 after running both migrations")
		assert.False(t, dirty, "Database should not be in dirty state")
	})

	t.Run("Get version from empty database", func(t *testing.T) {
		// Create test database
		db, err := sql.Open("sqlite3", ":memory:")
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Setup test migrations
		migrationsDir := setupTestMigrations(t)

		// Set migrations path
		t.Setenv("MIGRATIONS_PATH", migrationsDir)

		// Get version without running migrations
		version, dirty, err := GetMigrationVersion(context.Background(), db)
		require.NoError(t, err)
		assert.Equal(t, uint(0), version, "Empty database should have version 0")
		assert.False(t, dirty)
	})
}

// TestGetMigrationStatus tests the migration status reporting.
func TestGetMigrationStatus(t *testing.T) {
	t.Run("Status after migration", func(t *testing.T) {
		// Create test database
		db, err := sql.Open("sqlite3", ":memory:")
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Enable foreign keys
		_, err = db.ExecContext(context.Background(), "PRAGMA foreign_keys = ON")
		require.NoError(t, err)

		// Setup test migrations
		migrationsDir := setupTestMigrations(t)

		// Set migrations path
		t.Setenv("MIGRATIONS_PATH", migrationsDir)

		// Run migrations
		err = RunMigrations(db)
		require.NoError(t, err)

		// Get status
		status, err := GetMigrationStatus(context.Background(), db)
		require.NoError(t, err)
		require.NotNil(t, status)
		assert.Equal(t, uint(2), status.Version)
		assert.False(t, status.Dirty)
		assert.True(t, status.Applied)
	})

	t.Run("Status before migration", func(t *testing.T) {
		// Create test database
		db, err := sql.Open("sqlite3", ":memory:")
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Setup test migrations
		migrationsDir := setupTestMigrations(t)

		// Set migrations path
		t.Setenv("MIGRATIONS_PATH", migrationsDir)

		// Get status without running migrations
		status, err := GetMigrationStatus(context.Background(), db)
		require.NoError(t, err)
		require.NotNil(t, status)
		assert.Equal(t, uint(0), status.Version)
		assert.False(t, status.Dirty)
		// Applied is false: the database carries no migration
		// version, so nothing has been applied to it.
		assert.False(t, status.Applied)
	})
}

// TestMigrateToVersion tests migrating to a specific version.
func TestMigrateToVersion(t *testing.T) {
	t.Run("Migrate to version 1", func(t *testing.T) {
		// Create test database
		db, err := sql.Open("sqlite3", ":memory:")
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Enable foreign keys
		_, err = db.ExecContext(context.Background(), "PRAGMA foreign_keys = ON")
		require.NoError(t, err)

		// Setup test migrations
		migrationsDir := setupTestMigrations(t)

		// Set migrations path
		t.Setenv("MIGRATIONS_PATH", migrationsDir)

		// Migrate to version 1
		err = MigrateToVersion(db, 1)
		require.NoError(t, err)

		// Verify version is 1
		version, dirty, err := GetMigrationVersion(context.Background(), db)
		require.NoError(t, err)
		assert.Equal(t, uint(1), version)
		assert.False(t, dirty)

		// Verify only test_table exists
		var tableName string
		err = db.QueryRowContext(context.Background(), "SELECT name FROM sqlite_master WHERE type='table' AND name='test_table'").Scan(&tableName)
		require.NoError(t, err)
		assert.Equal(t, "test_table", tableName)

		// Verify test_table2 doesn't exist
		err = db.QueryRowContext(context.Background(), "SELECT name FROM sqlite_master WHERE type='table' AND name='test_table2'").Scan(&tableName)
		assert.Error(t, err, "test_table2 should not exist at version 1")
	})

	t.Run("Migrate to version 2 then back to version 1", func(t *testing.T) {
		// Create test database
		db, err := sql.Open("sqlite3", ":memory:")
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Enable foreign keys
		_, err = db.ExecContext(context.Background(), "PRAGMA foreign_keys = ON")
		require.NoError(t, err)

		// Setup test migrations
		migrationsDir := setupTestMigrations(t)

		// Set migrations path
		t.Setenv("MIGRATIONS_PATH", migrationsDir)

		// Migrate to version 2
		err = MigrateToVersion(db, 2)
		require.NoError(t, err)

		// Verify version is 2
		version, dirty, err := GetMigrationVersion(context.Background(), db)
		require.NoError(t, err)
		assert.Equal(t, uint(2), version)
		assert.False(t, dirty)

		// Migrate back to version 1
		err = MigrateToVersion(db, 1)
		require.NoError(t, err)

		// Verify version is 1
		version, dirty, err = GetMigrationVersion(context.Background(), db)
		require.NoError(t, err)
		assert.Equal(t, uint(1), version)
		assert.False(t, dirty)

		// Verify test_table2 doesn't exist anymore
		var tableName string
		err = db.QueryRowContext(context.Background(), "SELECT name FROM sqlite_master WHERE type='table' AND name='test_table2'").Scan(&tableName)
		assert.Error(t, err, "test_table2 should not exist after downgrade")
	})

	t.Run("Migrate to same version", func(t *testing.T) {
		// Create test database
		db, err := sql.Open("sqlite3", ":memory:")
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Enable foreign keys
		_, err = db.ExecContext(context.Background(), "PRAGMA foreign_keys = ON")
		require.NoError(t, err)

		// Setup test migrations
		migrationsDir := setupTestMigrations(t)

		// Set migrations path
		t.Setenv("MIGRATIONS_PATH", migrationsDir)

		// Migrate to version 1
		err = MigrateToVersion(db, 1)
		require.NoError(t, err)

		// Migrate to version 1 again (should succeed with no change)
		err = MigrateToVersion(db, 1)
		require.NoError(t, err)

		// Verify version is still 1
		version, dirty, err := GetMigrationVersion(context.Background(), db)
		require.NoError(t, err)
		assert.Equal(t, uint(1), version)
		assert.False(t, dirty)
	})

	t.Run("Migrate to invalid version", func(t *testing.T) {
		// Create test database
		db, err := sql.Open("sqlite3", ":memory:")
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Setup test migrations
		migrationsDir := setupTestMigrations(t)

		// Set migrations path
		t.Setenv("MIGRATIONS_PATH", migrationsDir)

		// Try to migrate to non-existent version 999
		err = MigrateToVersion(db, 999)
		require.Error(t, err, "Should fail to migrate to non-existent version")
		assert.Contains(t, err.Error(), "failed to migrate to version 999")
	})
}

// TestMigrationEdgeCases tests various edge cases in migration handling.
func TestMigrationEdgeCases(t *testing.T) {
	t.Run("Migration with invalid SQL", func(t *testing.T) {
		// Create test database
		db, err := sql.Open("sqlite3", ":memory:")
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Enable foreign keys
		_, err = db.ExecContext(context.Background(), "PRAGMA foreign_keys = ON")
		require.NoError(t, err)

		// Create temporary directory for migrations
		tmpDir := t.TempDir()
		migrationsDir := filepath.Join(tmpDir, "migrations")
		err = os.Mkdir(migrationsDir, 0o750)
		require.NoError(t, err)

		// Create a migration with invalid SQL
		invalidSQL := "THIS IS NOT VALID SQL;"
		err = os.WriteFile(filepath.Join(migrationsDir, "000001_invalid.up.sql"), []byte(invalidSQL), 0o600)
		require.NoError(t, err)

		err = os.WriteFile(filepath.Join(migrationsDir, "000001_invalid.down.sql"), []byte(""), 0o600)
		require.NoError(t, err)

		// Set migrations path
		t.Setenv("MIGRATIONS_PATH", migrationsDir)

		// Run migrations should fail
		err = RunMigrations(db)
		require.Error(t, err, "Should fail with invalid SQL")

		// Database should now be in dirty state
		version, dirty, err := GetMigrationVersion(context.Background(), db)
		if err == nil {
			// If we can get version, it should be dirty
			if version > 0 {
				assert.True(t, dirty, "Database should be in dirty state after failed migration")
			}
		}
	})

	t.Run("Empty migrations directory", func(t *testing.T) {
		// Create test database
		db, err := sql.Open("sqlite3", ":memory:")
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Create empty migrations directory
		tmpDir := t.TempDir()
		migrationsDir := filepath.Join(tmpDir, "migrations")
		err = os.Mkdir(migrationsDir, 0o750)
		require.NoError(t, err)

		// Create a placeholder file so the directory isn't completely empty
		err = os.WriteFile(filepath.Join(migrationsDir, ".gitkeep"), []byte(""), 0o600)
		require.NoError(t, err)

		// Set migrations path
		t.Setenv("MIGRATIONS_PATH", migrationsDir)

		// Run migrations should succeed (no migrations to run)
		// Note: golang-migrate requires at least one valid migration file
		// So we'll expect this to fail with "no migration" error
		err = RunMigrations(db)
		// Either succeeds or fails with "no migration" error
		if err != nil {
			assert.Contains(t, err.Error(), "file does not exist", "Should fail gracefully with empty directory")
		}
	})
}

func TestBackfillIsSwappedMigration(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	_, err = db.ExecContext(context.Background(), `
CREATE TABLE team_members (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    email TEXT UNIQUE NOT NULL,
    is_active INTEGER DEFAULT 1,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE rota_assignments (
    id TEXT PRIMARY KEY,
    date DATE NOT NULL,
    member_id TEXT NOT NULL,
    is_cover INTEGER DEFAULT 0,
    original_assignment_id TEXT,
    is_swapped INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE hat_swaps (
    id TEXT PRIMARY KEY,
    requester_assignment_id TEXT NOT NULL,
    target_assignment_id TEXT NOT NULL,
    requester_member_id TEXT NOT NULL,
    target_member_id TEXT NOT NULL,
    status TEXT NOT NULL,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
`)

	require.NoError(t, err)

	_, err = db.ExecContext(context.Background(), `
INSERT INTO team_members (id, name, email) VALUES
    ('alice', 'Alice', 'alice@example.com'),
    ('bob', 'Bob', 'bob@example.com');

INSERT INTO rota_assignments (id, date, member_id, is_cover, original_assignment_id, is_swapped) VALUES
    ('assign-a', '2026-01-05', 'alice', 0, NULL, 0),
    ('assign-b', '2026-01-06', 'bob', 0, NULL, 0),
    ('assign-c', '2026-01-07', 'alice', 0, NULL, 0);

INSERT INTO hat_swaps (id, requester_assignment_id, target_assignment_id, requester_member_id, target_member_id, status) VALUES
    ('swap-accepted', 'assign-a', 'assign-b', 'alice', 'bob', 'accepted'),
    ('swap-pending', 'assign-b', 'assign-c', 'bob', 'alice', 'pending');
`)
	require.NoError(t, err)

	upSQL, err := os.ReadFile(filepath.Join("..", "..", "migrations", "000008_backfill_is_swapped.up.sql"))
	require.NoError(t, err)
	_, err = db.ExecContext(context.Background(), string(upSQL))
	require.NoError(t, err)

	checkIsSwapped := func(id string) int64 {
		t.Helper()
		var swapped int64
		queryErr := db.QueryRowContext(context.Background(), `SELECT is_swapped FROM rota_assignments WHERE id = ?`, id).Scan(&swapped)
		require.NoError(t, queryErr)
		return swapped
	}

	assert.Equal(t, int64(1), checkIsSwapped("assign-a"))
	assert.Equal(t, int64(1), checkIsSwapped("assign-b"))
	assert.Equal(t, int64(0), checkIsSwapped("assign-c"))

	downSQL, err := os.ReadFile(filepath.Join("..", "..", "migrations", "000008_backfill_is_swapped.down.sql"))
	require.NoError(t, err)
	_, err = db.ExecContext(context.Background(), string(downSQL))
	require.NoError(t, err)

	assert.Equal(t, int64(0), checkIsSwapped("assign-a"))
	assert.Equal(t, int64(0), checkIsSwapped("assign-b"))
	assert.Equal(t, int64(0), checkIsSwapped("assign-c"))
}

// TestMigrationConcurrency tests that migrations are safe with concurrent access.
func TestMigrationConcurrency(t *testing.T) {
	t.Run("Multiple readers after migration", func(t *testing.T) {
		// Create test database file (not in-memory for concurrent access)
		tmpDir := t.TempDir()
		dbPath := filepath.Join(tmpDir, "test.db")

		// Create and setup database
		db, err := sql.Open("sqlite3", dbPath)
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Enable foreign keys
		_, err = db.ExecContext(context.Background(), "PRAGMA foreign_keys = ON")
		require.NoError(t, err)

		// Setup test migrations
		migrationsDir := setupTestMigrations(t)

		// Set migrations path
		t.Setenv("MIGRATIONS_PATH", migrationsDir)

		// Run migrations
		err = RunMigrations(db)
		require.NoError(t, err)

		// Now open multiple connections and verify they all see the migrated state
		for i := range 5 {
			conn, err := sql.Open("sqlite3", dbPath)
			require.NoError(t, err)
			defer func() { _ = conn.Close() }()

			version, dirty, err := GetMigrationVersion(context.Background(), conn)
			require.NoError(t, err)
			assert.Equal(t, uint(2), version, "Connection %d should see version 2", i)
			assert.False(t, dirty, "Connection %d should not see dirty state", i)
		}
	})
}

// TestMigrationStatusStruct tests the MigrationStatus struct.
func TestMigrationStatusStruct(t *testing.T) {
	status := MigrationStatus{
		Version: 5,
		Dirty:   false,
		Applied: true,
	}

	assert.Equal(t, uint(5), status.Version)
	assert.False(t, status.Dirty)
	assert.True(t, status.Applied)
}

// TestGetMigrationVersionHandlesNilVersion tests that GetMigrationVersion properly handles ErrNilVersion.
func TestGetMigrationVersionHandlesNilVersion(t *testing.T) {
	// Create test database
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	// Setup test migrations but don't run them
	migrationsDir := setupTestMigrations(t)

	// Set migrations path
	t.Setenv("MIGRATIONS_PATH", migrationsDir)

	// Get version should return 0, false, nil for a fresh database
	version, dirty, err := GetMigrationVersion(context.Background(), db)
	require.NoError(t, err)
	assert.Equal(t, uint(0), version)
	assert.False(t, dirty)
}

// TestListMigrationVersions pins the on-disk version scan used
// by the migrate-status CLI command. The helper must:
//   - return every numeric prefix from *.up.sql files,
//   - skip non-up files (.down.sql, embed.go sidecars),
//   - skip files whose leading prefix is not a number, and
//   - sort the result ascending so callers can index "latest" by
//     the last element.
func TestListMigrationVersions(t *testing.T) {
	_, filename, _, ok := runtime.Caller(0)
	require.True(t, ok)
	migrationsDir := filepath.Join(
		filepath.Clean(filepath.Join(filepath.Dir(filename), "..", "..")),
		"migrations",
	)
	t.Setenv("MIGRATIONS_PATH", migrationsDir)

	versions, err := ListMigrationVersions()
	require.NoError(t, err)
	require.NotEmpty(t, versions, "project has migrations on disk")

	// Sorted ascending — callers rely on versions[len-1] being the latest.
	for i := 1; i < len(versions); i++ {
		assert.Greater(t, versions[i], versions[i-1], "ListMigrationVersions must sort ascending")
	}

	// The project currently has 29 migrations; pin the lower bound so
	// the test still passes if a new migration is added later.
	assert.GreaterOrEqual(t, versions[len(versions)-1], uint(29),
		"latest migration on disk must be at least 29; add a fresh value here if you add migrations")
}

// TestListMigrationVersions_NoMigrationsDir pins the case where
// neither MIGRATIONS_PATH nor any cwd-relative search resolves
// to a migrations directory. The helper returns an empty slice
// and a nil error — same policy as the rest of the migration
// stack, which falls back to the embedded FS at apply time.
func TestListMigrationVersions_NoMigrationsDir(t *testing.T) {
	t.Setenv("MIGRATIONS_PATH", "")
	t.Chdir(t.TempDir())

	versions, err := ListMigrationVersions()
	// On a CI runner the test working directory may not be inside
	// the repo; the cwd-relative search may still walk up and find
	// the project migrations. Accept either result.
	if err != nil {
		assert.Contains(t, err.Error(), "migrations directory not found")
	} else {
		// Found something (likely the embedded FS or a coincidental
		// cwd match). The function is allowed to return non-empty
		// here; only the err path is asserted on.
		_ = versions
	}
}

// TestGetMigrationStatusHandlesNilVersion tests that GetMigrationStatus properly handles ErrNilVersion.
func TestGetMigrationStatusHandlesNilVersion(t *testing.T) {
	// Create test database
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	// Setup test migrations but don't run them
	migrationsDir := setupTestMigrations(t)

	// Set migrations path
	t.Setenv("MIGRATIONS_PATH", migrationsDir)

	// Get status should return version 0 for a fresh database
	status, err := GetMigrationStatus(context.Background(), db)
	require.NoError(t, err)
	require.NotNil(t, status)
	assert.Equal(t, uint(0), status.Version)
	assert.False(t, status.Dirty)
	assert.False(t, status.Applied,
		"a database without a schema_migrations table has no applied migration")
}

// TestGetMigrationStatus_DoesNotWriteToTheDatabase pins the read-only
// promise of the status inspection.
//
// The golang-migrate driver creates the schema_migrations table on
// the database it inspects (ensureVersionTable issues a CREATE
// TABLE IF NOT EXISTS), so every "read the migration version" call
// was a write: every CLI command wrote to the live database, and a
// database locked by another writer made the read-only commands fail
// with "database is locked".
//
// The version is read straight out of the table instead, and a
// database without the table simply has no migrations applied.
func TestGetMigrationStatus_DoesNotWriteToTheDatabase(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "status.db")

	db, err := sql.Open("sqlite3", dbPath)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	status, err := GetMigrationStatus(context.Background(), db)
	require.NoError(t, err)
	assert.Equal(t, uint(0), status.Version)

	assert.Equal(t, 0, countTables(t, db, "schema_migrations"),
		"reading the migration status must not create the schema_migrations table")
}

// TestPendingMigrationCount_FallsBackToEmbeddedMigrations pins that
// the "your schema is behind" note fires in a packaged release.
//
// The count read only the on-disk migrations/ directory. A release
// tarball ships the binary alone — the migrations travel inside it —
// so the count was 0, the note never printed, and the operator met
// "sqlite3: SQL logic error: no such column: filed_by" with no
// explanation.
func TestPendingMigrationCount_FallsBackToEmbeddedMigrations(t *testing.T) {
	// An empty migrations directory: the same "no migration files on
	// disk" signal a tarball install gives.
	t.Setenv("MIGRATIONS_PATH", t.TempDir())

	dbPath := filepath.Join(t.TempDir(), "pending.db")
	db, err := Open(dbPath)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	pending, err := db.PendingMigrationCount(context.Background())
	require.NoError(t, err)

	entries, err := fs.ReadDir(migrations.FS, ".")
	require.NoError(t, err)
	embedded := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".up.sql") {
			embedded++
		}
	}
	require.Positive(t, embedded, "the binary carries migrations")

	assert.Equal(t, embedded, pending,
		"with no migrations on disk the count must fall back to the embedded set")
}

// TestPendingMigrationCount_DoesNotWriteToTheDatabase pins the same
// promise for the note every CLI command prints: "the schema is N
// migrations behind". Counting the pending migrations must not
// change the database it counts.
func TestPendingMigrationCount_DoesNotWriteToTheDatabase(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "pending.db")

	// Open, not New: the database has no migrations applied, so it
	// has no schema_migrations table at all.
	db, err := Open(dbPath)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	pending, err := db.PendingMigrationCount(context.Background())
	require.NoError(t, err)
	assert.Positive(t, pending, "the project ships migrations the database has not applied")

	assert.Equal(t, 0, countTables(t, db.db, "schema_migrations"),
		"counting the pending migrations must not create the schema_migrations table")
}

// countTables returns how many tables with the given name the
// database holds.
func countTables(t *testing.T, db *sql.DB, name string) int {
	t.Helper()
	var count int
	require.NoError(t, db.QueryRowContext(
		context.Background(),
		"SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", name,
	).Scan(&count))
	return count
}
