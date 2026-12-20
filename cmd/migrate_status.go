package cmd

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/migrations"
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
	dbFile, err := dbPath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "migrate status: %v\n", err)
		os.Exit(1)
	}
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
func runMigrateStatus(ctx context.Context, dbPath string) (string, error) {
	sqlDB, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		return "", fmt.Errorf("open database %s: %w", dbPath, err)
	}
	defer func() { _ = sqlDB.Close() }()

	// The status is read with a plain SELECT: the command inspects
	// the schema as it is and never writes to it.
	status, err := database.GetMigrationStatus(ctx, sqlDB)
	if err != nil {
		return "", fmt.Errorf("read migration status: %w", err)
	}

	versions, source, err := migrationVersionSet()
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
	fmt.Fprintf(&b, "  Applied version: %d\n", status.Version)
	fmt.Fprintf(&b, "  Dirty:           %t\n", status.Dirty)
	fmt.Fprintf(&b, "  Latest known:    %d\n", latestKnown)
	fmt.Fprintf(&b, "  Pending:         %d\n", pending)
	fmt.Fprintf(&b, "  Migration set:   %s\n", source)
	if source == embeddedMigrationSource {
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

// embeddedMigrationSource names the migration set that lives inside
// the binary.
const embeddedMigrationSource = "embedded in the binary"

// migrationVersionSet returns the migration versions the server will
// apply, and where they came from.
//
// The runner prefers a migrations/ directory next to the binary over
// the embedded copy — the directory wins, so it is the set the
// server applies. When there is no directory on disk the embedded
// set is what the server applies, and it is what the status report
// must count against.
func migrationVersionSet() ([]uint, string, error) {
	onDisk, err := database.ListMigrationVersions()
	if err != nil {
		return nil, "", fmt.Errorf("list migrations on disk: %w", err)
	}
	if len(onDisk) > 0 {
		return onDisk, "migrations/ directory", nil
	}

	embedded, err := embeddedMigrationVersions()
	if err != nil {
		return nil, "", err
	}
	return embedded, embeddedMigrationSource, nil
}

// embeddedMigrationVersions returns the numeric prefixes of the
// migration files compiled into the binary, sorted ascending.
func embeddedMigrationVersions() ([]uint, error) {
	entries, err := fs.ReadDir(migrations.FS, ".")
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
