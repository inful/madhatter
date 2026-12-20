package database

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestNew_BusyTimeoutIsShorterThanTheHTTPWriteTimeout pins the
// collision behavior: when one connection holds the write lock, a
// write on another pooled connection must fail quickly rather than
// outlast the server's 15s HTTP write timeout.
//
// With the driver's default (60s) a colliding POST blocked past the
// timeout, so the client got a dead connection instead of an error
// and the write was lost.
func TestNew_BusyTimeoutIsShorterThanTheHTTPWriteTimeout(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	_, err := db.ExecContext(ctx, "CREATE TABLE busy_probe (id INTEGER PRIMARY KEY, v TEXT)")
	require.NoError(t, err)

	// Connection A takes the write lock and keeps it.
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, "INSERT INTO busy_probe (v) VALUES ('holder')")
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	// Connection B must give up well before the HTTP write timeout.
	start := time.Now()
	_, err = db.ExecContext(ctx, "INSERT INTO busy_probe (v) VALUES ('second')")
	elapsed := time.Since(start)

	require.Error(t, err, "a second writer must not succeed while the lock is held")
	require.Less(t, elapsed, 15*time.Second,
		"the busy wait must be shorter than the HTTP write timeout, got %v", elapsed)
}

// TestNew_KeepsInMemoryDSN guards the test fixtures: ":memory:" must
// not be turned into a file URI, or the driver would parse the query
// string as part of the filename. The in-memory form is a URI of its
// own, so it carries the same per-connection pragmas as the file
// form — see dsn() and TestNew_PragmasHoldOnEveryPooledConnection.
func TestNew_KeepsInMemoryDSN(t *testing.T) {
	require.Equal(t, "file:already-a-uri.db?_pragma=busy_timeout(1)", dsn("file:already-a-uri.db?_pragma=busy_timeout(1)"))

	inMemory := dsn(":memory:")
	require.Contains(t, inMemory, "mode=memory",
		"the in-memory database must be a URI, so it carries the pragmas")
	require.Contains(t, inMemory, "_pragma=secure_delete(1)")
	require.NotEqual(t, inMemory, dsn(":memory:"),
		"two in-memory databases must not share one database")

	for _, want := range []string{
		"file:support_rota.db?",
		"_pragma=busy_timeout(5000)",
		"_pragma=journal_mode(WAL)",
		"_pragma=foreign_keys(1)",
		"_pragma=secure_delete(1)",
		"_pragma=temp_store(2)",
		"_pragma=synchronous(1)",
	} {
		require.Contains(t, dsn("support_rota.db"), want)
	}
	require.Contains(t, dsn(filepath.Join("/tmp/x", "test.db")), "_pragma=busy_timeout(5000)")
}
