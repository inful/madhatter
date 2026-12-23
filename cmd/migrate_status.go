package cmd

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/inful/madhatter/internal/database"
	_ "github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/embed"
)

// migrateStatusCommand prints the migration status of the production
// database. It deliberately opens the database directly via database/sql
// rather than calling database.New, so a dirty or pending schema does
// not block the inspection: New would auto-advance via RunMigrations
// and refuse to even open a dirty DB. Status inspection must read the
// schema as-is and let the operator decide what to do next.
//
// Routing to this command happens in cmd/root.go:Execute before the
// database.New call so the dispatcher logic stays a single map.
func migrateStatusCommand(ctx context.Context) {
	// The same file the application opens. Before this it read the
	// relative default, so on a deployment with DATABASE_PATH set it
	// inspected a different file than the one in use.
	//
	// The path is resolved without the existence check dbPath() makes:
	// the app must not create an empty database at a named path, but
	// this command never writes, and the operator asks about a
	// database that is not there yet on a fresh install.
	dbFile := dbPathForInspection()
	report, err := runMigrateStatus(ctx, dbFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "migrate status: %v\n", err)
		os.Exit(1)
	}
	log.Print(report)
}

// runMigrateStatus builds the human-readable migration status
// report for the database at dbPath. Returns the report as a
// single multi-line string so the CLI caller can print it
// directly and so tests can assert on its contents without
// capturing stdout.
//
// The migration set is the one the server will apply: the files in
// the migrations/ directory next to the binary when there is one,
// the set compiled into the binary otherwise. The release tarball
// ships the binary alone — the migrations travel inside it — so
// counting only the directory would report "Pending: 0" on a
// database that is 34 migrations behind.
// readMigrationStatus reads the schema's migration state without
// writing to it.
//
// The command never writes to the database, and opening a path that
// does not exist CREATES the file: `migrate status` in an empty
// directory left a 0-byte database behind, and the server would then
// open that empty file instead of the live one. A database that is
// not there yet is a fresh one: nothing applied, every migration to
// apply.
func readMigrationStatus(ctx context.Context, dbPath string) (*database.MigrationStatus, bool, error) {
	if _, err := os.Stat(dbPath); err != nil { //nolint:gosec // G703: the path is the operator's own database file, not user input
		if !errors.Is(err, os.ErrNotExist) {
			return nil, false, fmt.Errorf("read database %s: %w", dbPath, err)
		}
		return &database.MigrationStatus{}, false, nil
	}

	sqlDB, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		return nil, false, fmt.Errorf("open database %s: %w", dbPath, err)
	}
	defer func() { _ = sqlDB.Close() }()

	// The status is read with a plain SELECT: the command inspects
	// the schema as it is and never writes to it.
	status, err := database.GetMigrationStatus(ctx, sqlDB)
	if err != nil {
		return nil, false, fmt.Errorf("read migration status: %w", err)
	}
	return status, true, nil
}

func runMigrateStatus(ctx context.Context, dbPath string) (string, error) {
	status, exists, err := readMigrationStatus(ctx, dbPath)
	if err != nil {
		return "", err
	}

	versions, source, err := database.MigrationVersionSet()
	if err != nil {
		return "", err
	}

	var latestKnown uint
	if len(versions) > 0 {
		latestKnown = versions[len(versions)-1]
	}
	pending := 0
	for _, v := range versions {
		if v > status.Version {
			pending++
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Database: %s\n", dbPath)
	if !exists {
		fmt.Fprintf(&b, "  (no database file yet — the server creates one on its first start)\n")
	}
	fmt.Fprintf(&b, "  Applied version: %d\n", status.Version)
	fmt.Fprintf(&b, "  Dirty:           %t\n", status.Dirty)
	fmt.Fprintf(&b, "  Latest known:    %d\n", latestKnown)
	fmt.Fprintf(&b, "  Pending:         %d\n", pending)
	fmt.Fprintf(&b, "  Migration set:   %s\n", source)
	if source == database.EmbeddedMigrationSource {
		fmt.Fprint(&b, "\n")
		fmt.Fprint(&b, "The release tarball ships its migrations inside the binary:\n")
		fmt.Fprint(&b, "there is no migrations/ directory next to the binary, so the\n")
		fmt.Fprint(&b, "server applies the embedded set.\n")
	}
	if status.Dirty {
		fmt.Fprint(&b, "\n")
		fmt.Fprint(&b, "WARNING: the database is in a dirty state. golang-migrate\n")
		fmt.Fprint(&b, "refuses to advance past a dirty schema; inspect the failing\n")
		fmt.Fprint(&b, "migration manually, then clear the flag with:\n")
		fmt.Fprint(&b, "  UPDATE schema_migrations SET dirty = 0;\n")
	}
	return b.String(), nil
}
