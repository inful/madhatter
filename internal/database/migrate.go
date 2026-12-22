package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/sqlite"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	embeddedmigrations "github.com/inful/madhatter/migrations"
)

var errMigrationsNotFound = errors.New("migrations directory not found")

// getMigrationsPath returns the absolute path to the migrations directory.
// It tries to find the migrations directory by looking up from the current directory
// until it finds one that contains a migrations folder.
func getMigrationsPath() (string, error) {
	// First, try MIGRATIONS_PATH environment variable
	if path := os.Getenv("MIGRATIONS_PATH"); path != "" {
		abs, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(abs); err != nil { // #nosec G703 -- MIGRATIONS_PATH is an operator-provided local filesystem path.
			return "", fmt.Errorf("MIGRATIONS_PATH does not exist: %w", err)
		}
		return abs, nil
	}

	// Try to find migrations directory relative to current working directory
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}

	// Check current directory and up to 3 levels up
	for range 4 {
		testPath := filepath.Join(cwd, "migrations")
		if _, err := os.Stat(testPath); err == nil {
			return testPath, nil
		}
		cwd = filepath.Dir(cwd)
	}

	// As a last resort, try relative to this source file
	_, filename, _, ok := runtime.Caller(0)
	if ok {
		dir := filepath.Dir(filename)
		// Go up to project root (internal/database -> internal -> root)
		projectRoot := filepath.Join(dir, "..", "..")
		migrationsPath := filepath.Join(projectRoot, "migrations")
		if _, err := os.Stat(migrationsPath); err == nil {
			abs, err := filepath.Abs(migrationsPath)
			if err != nil {
				return "", err
			}
			return abs, nil
		}
	}

	return "", errMigrationsNotFound
}

func newMigrator(db *sql.DB) (*migrate.Migrate, error) {
	// Create database driver
	driver, err := sqlite.WithInstance(db, &sqlite.Config{})
	if err != nil {
		return nil, fmt.Errorf("failed to create database driver: %w", err)
	}

	// Prefer filesystem migrations if present; fall back to embedded migrations.
	migrationsPath, err := getMigrationsPath()
	if err == nil {
		m, createErr := migrate.NewWithDatabaseInstance(
			"file://"+migrationsPath,
			"sqlite",
			driver,
		)
		if createErr != nil {
			return nil, fmt.Errorf("failed to create migration instance: %w", createErr)
		}
		return m, nil
	}
	if !errors.Is(err, errMigrationsNotFound) {
		return nil, fmt.Errorf("failed to get migrations path: %w", err)
	}

	sourceDriver, err := iofs.New(embeddedmigrations.FS, ".")
	if err != nil {
		return nil, fmt.Errorf("failed to create embedded migrations source: %w", err)
	}

	m, err := migrate.NewWithInstance(
		"iofs",
		sourceDriver,
		"sqlite",
		driver,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create embedded migration instance: %w", err)
	}

	return m, nil
}

// RunMigrations executes all pending database migrations.
// It uses migration files from the migrations directory at the project root.
func RunMigrations(db *sql.DB) error {
	m, err := newMigrator(db)
	if err != nil {
		return err
	}

	// Run migrations
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("failed to run migrations: %w", err)
	}

	return nil
}

// GetMigrationVersion returns the current migration version of the database.
//
// The version is read straight out of the schema_migrations table —
// no golang-migrate driver. That driver's ensureVersionTable issues
// a CREATE TABLE IF NOT EXISTS on the database it inspects, so
// reading the version was a write: every CLI command wrote to the
// live database, and a database another writer had locked made the
// read-only commands fail with "database is locked" (after having
// written anyway).
//
// A database without the table has no migrations applied: version 0,
// not dirty.
func GetMigrationVersion(ctx context.Context, db *sql.DB) (uint, bool, error) {
	var tables int
	if err := db.QueryRowContext(ctx,
		"SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?",
		"schema_migrations").Scan(&tables); err != nil {
		return 0, false, fmt.Errorf("read the migration version: %w", err)
	}
	if tables == 0 {
		return 0, false, nil
	}

	var version uint
	var dirty bool
	if err := db.QueryRowContext(ctx, "SELECT version, dirty FROM schema_migrations").Scan(&version, &dirty); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("read the migration version: %w", err)
	}
	return version, dirty, nil
}

// MigrationStatus returns information about the current migration state.
type MigrationStatus struct {
	Version uint
	Dirty   bool
	// Applied reports whether the database carries a migration
	// version at all — a database that was never migrated has no
	// schema_migrations table.
	Applied bool
}

// GetMigrationStatus returns detailed migration status information.
func GetMigrationStatus(ctx context.Context, db *sql.DB) (*MigrationStatus, error) {
	version, dirty, err := GetMigrationVersion(ctx, db)
	if err != nil {
		return nil, err
	}

	return &MigrationStatus{
		Version: version,
		Dirty:   dirty,
		Applied: version > 0 || dirty,
	}, nil
}

// PendingMigrationCount returns how many migrations are on disk but
// not applied to the database.
//
// Only the server applies them, so the CLI commands use this to tell
// the operator that the schema is behind — the alternative is a bare
// "no such table" from SQLite.
//
// The count is a read: it must not write to the database it counts.
func (db *DB) PendingMigrationCount(ctx context.Context) (int, error) {
	status, err := GetMigrationStatus(ctx, db.db)
	if err != nil {
		return 0, err
	}
	versions, _, err := MigrationVersionSet()
	if err != nil {
		return 0, err
	}
	pending := 0
	for _, v := range versions {
		if v > status.Version {
			pending++
		}
	}
	return pending, nil
}

// The two places the migration set can come from. The strings name
// the source in the operator-facing reports.
const (
	// OnDiskMigrationSource names the migrations/ directory next to
	// the binary.
	OnDiskMigrationSource = "migrations/ directory"
	// EmbeddedMigrationSource names the migrations compiled into the
	// binary — the release tarball ships the binary alone.
	EmbeddedMigrationSource = "embedded in the binary"
)

// MigrationVersionSet returns the migration versions the server will
// apply, and where they came from.
//
// The runner prefers a migrations/ directory next to the binary over
// the embedded copy — the directory wins, so it is the set the server
// applies. When there is no directory on disk the embedded set is
// what the server applies, and it is what a status report and the
// pending count must count against.
func MigrationVersionSet() ([]uint, string, error) {
	onDisk, err := ListMigrationVersions()
	if err != nil {
		return nil, "", fmt.Errorf("list migrations on disk: %w", err)
	}
	if len(onDisk) > 0 {
		return onDisk, OnDiskMigrationSource, nil
	}

	embedded, err := EmbeddedMigrationVersions()
	if err != nil {
		return nil, "", err
	}
	return embedded, EmbeddedMigrationSource, nil
}

// EmbeddedMigrationVersions returns the numeric prefixes of the
// migration files compiled into the binary, sorted ascending.
func EmbeddedMigrationVersions() ([]uint, error) {
	entries, err := fs.ReadDir(embeddedmigrations.FS, ".")
	if err != nil {
		return nil, fmt.Errorf("read embedded migrations: %w", err)
	}

	versions := make([]uint, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".up.sql") {
			continue
		}
		prefix, _, _ := strings.Cut(e.Name(), "_")
		v, parseErr := strconv.ParseUint(prefix, 10, 32)
		if parseErr != nil {
			continue
		}
		versions = append(versions, uint(v))
	}
	slices.Sort(versions)
	return versions, nil
}

// MigrateToVersion migrates the database to a specific version.
// Use with caution - this can migrate up or down.
func MigrateToVersion(db *sql.DB, version uint) error {
	m, err := newMigrator(db)
	if err != nil {
		return err
	}

	// Migrate to specific version
	if err := m.Migrate(version); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("failed to migrate to version %d: %w", version, err)
	}

	return nil
}

// ListMigrationVersions returns the numeric prefixes of every
// *.up.sql file in the migrations directory, sorted ascending.
//
// Used by the migrate-status CLI command to display
// "latest on disk" and "pending" counts alongside the applied
// version. Returns an empty slice and a nil error when no
// migrations directory is found on disk — that's the production
// "binary packaged without embedded migrations" path. The
// apply-time migration runner falls back to embedded migrations
// in that case, but a status inspection has nothing to report.
//
// Files whose name does not start with a numeric prefix are
// silently skipped (e.g. the .gitkeep placeholder); parse errors
// do not abort the listing. The intent is "best-effort count";
// strict validation belongs in a future migrate-validate command.
func ListMigrationVersions() ([]uint, error) {
	path, err := getMigrationsPath()
	if err != nil {
		if errors.Is(err, errMigrationsNotFound) {
			return nil, nil
		}
		return nil, err
	}

	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("read migrations dir: %w", err)
	}

	versions := make([]uint, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".up.sql") {
			continue
		}
		// Filename format: NNNNNN_description.up.sql. strings.Cut
		// splits on the first underscore so descriptive names with
		// embedded underscores still parse to their numeric prefix.
		prefix, _, _ := strings.Cut(name, "_")
		v, parseErr := strconv.ParseUint(prefix, 10, 32)
		if parseErr != nil {
			continue
		}
		versions = append(versions, uint(v))
	}
	slices.Sort(versions)
	return versions, nil
}
