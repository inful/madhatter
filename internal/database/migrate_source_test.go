package database

import (
	"context"
	"database/sql"
	"testing"

	_ "github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/embed"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMigrationRunnerAndReporterAgreeOnAnEmptyDirectory pins that
// the runner and the reporter name the same migration set.
//
// A migrations/ directory next to the binary that holds no *.up.sql
// is not a migration set: golang-migrate's First() fails on it and
// the server refuses to start ("failed to run migrations: first .:
// file does not exist"), while the status report counted the
// embedded set and said "Pending: 0" for the very database the
// server cannot open.
func TestMigrationRunnerAndReporterAgreeOnAnEmptyDirectory(t *testing.T) {
	// A directory with no migrations in it.
	t.Setenv("MIGRATIONS_PATH", t.TempDir())

	// The reporter counts the embedded set.
	versions, source, err := MigrationVersionSet()
	require.NoError(t, err)
	assert.Equal(t, EmbeddedMigrationSource, source,
		"an empty directory is not a migration set")
	require.NotEmpty(t, versions, "the binary carries migrations")

	// The runner applies the same set.
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	require.NoError(t, RunMigrations(db),
		"the runner must fall back to the embedded set")

	applied, dirty, err := GetMigrationVersion(context.Background(), db)
	require.NoError(t, err)
	assert.False(t, dirty)
	assert.Equal(t, versions[len(versions)-1], applied,
		"the runner must apply the set the reporter counts")
}
