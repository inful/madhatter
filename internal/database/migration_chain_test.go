package database

import (
	"context"
	"database/sql"
	"path/filepath"
	"runtime"
	"testing"

	_ "github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/embed"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests replay the migration chain in a throwaway database to
// pin the promises the migrations make about the data that survives
// them. Every migration that rebuilds a table has to keep the rows,
// and every migration that rolls a table back has to keep the rows
// the tables that are still there own.
//
// The database is opened with the app's DSN, so foreign keys are
// enforced on every connection - the same thing the server does.

// chainMigrationsDir returns the migrations directory of the repo.
func chainMigrationsDir(t *testing.T) string {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Join(filepath.Dir(filename), "..", "..", "migrations")
}

// openChainDB opens a throwaway database with the app's pragmas and
// points the migration runner at the repo's migrations.
func openChainDB(t *testing.T) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "chain.db")
	db, err := sql.Open("sqlite3", dsn(path))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.PingContext(context.Background()))
	t.Setenv("MIGRATIONS_PATH", chainMigrationsDir(t))
	return db
}

// chainRows counts the rows of a table. A table that does not exist
// counts as -1, so a test can tell "gone" from "emptied".
func chainRows(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(context.Background(),
		"SELECT count(*) FROM "+table).Scan(&n); err != nil {
		return -1
	}
	return n
}

// chainHasIndex reports whether an index exists.
func chainHasIndex(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRowContext(context.Background(),
		"SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = ?", name).Scan(&n))
	return n > 0
}

// chainHasColumn reports whether a table has a column.
func chainHasColumn(t *testing.T, db *sql.DB, table, column string) bool {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), "PRAGMA table_info("+table+")")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			cid        int
			name       string
			ctype      string
			notNull    int
			dflt       sql.NullString
			primaryKey int
		)
		require.NoError(t, rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &primaryKey))
		if name == column {
			return true
		}
	}
	return false
}

// seedChainData fills the tables the down-chain test watches.
func seedChainData(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.ExecContext(context.Background(), `
INSERT INTO users (id, email, name, provider, provider_id)
VALUES ('u1', 'u1@example.com', 'User One', 'p', 'p1');

INSERT INTO team_members (id, name, email)
VALUES ('m1', 'Alice', 'a@example.com'), ('m2', 'Bob', 'b@example.com');

INSERT INTO leave_proposals (id, member_id, start_date, end_date, status)
VALUES ('lp1', 'm1', '2026-01-05', '2026-01-06', 'proposed');

INSERT INTO leave_records (id, member_id, start_date, end_date, status, source_proposal_id)
VALUES ('l1', 'm1', '2026-01-05', '2026-01-06', 'approved', 'lp1');

INSERT INTO rota_assignments (id, date, member_id, is_cover, original_assignment_id)
VALUES ('orig', '2026-01-05', 'm1', 0, NULL),
       ('cov',  '2026-01-05', 'm2', 1, 'orig');

INSERT INTO calendar_subscriptions (id, member_id, token)
VALUES ('cs1', 'm1', 'tok1');

INSERT INTO hat_swaps (id, requester_assignment_id, target_assignment_id,
                       requester_member_id, target_member_id, status)
VALUES ('hs1', 'orig', 'cov', 'm1', 'm2', 'pending');

INSERT INTO wfh_requests (id, member_id, date, status, is_recurring,
                          is_admin_marked, marked_by, marked_at, denial_reason)
VALUES ('w1', 'm1', '2026-01-05', 'approved', 1, 1, 'u1', CURRENT_TIMESTAMP, 'because');

INSERT INTO wfh_assignment_swaps (id, requester_wfh_request_id, target_member_id,
                                  swap_date, status)
VALUES ('ws1', 'w1', 'm2', '2026-01-05', 'pending');

INSERT INTO wfh_co_presence (co_presence_id, working_date, member_id_a, member_id_b)
VALUES ('cp1', '2026-01-05', 'm1', 'm2');

INSERT INTO notification_preferences (member_id) VALUES ('m1');
`)
	require.NoError(t, err)
}

// TestMigrationChain_UpKeepsCoverLink pins that migration 000003
// keeps the link from a cover to the assignment it covers.
//
// The rebuild used to copy the rows into the new table first and drop
// the old table afterwards. With foreign keys on, the DROP performs an
// implicit DELETE FROM, and the new table's self-referencing foreign
// key (ON DELETE SET NULL) fired against the rows that were already
// copied: every cover lost its link to the original and the rota
// engine could no longer find the cover of a leave.
func TestMigrationChain_UpKeepsCoverLink(t *testing.T) {
	db := openChainDB(t)

	require.NoError(t, MigrateToVersion(db, 2))

	_, err := db.ExecContext(context.Background(), `
INSERT INTO team_members (id, name, email) VALUES ('m1', 'Alice', 'a@example.com');
INSERT INTO rota_assignments (id, date, member_id, is_cover, original_assignment_id)
VALUES ('orig', '2026-01-05', 'm1', 0, NULL),
       ('cov',  '2026-01-05', 'm1', 1, 'orig');
`)
	require.NoError(t, err)

	require.NoError(t, MigrateToVersion(db, 3))

	var link sql.NullString
	require.NoError(t, db.QueryRowContext(context.Background(),
		"SELECT original_assignment_id FROM rota_assignments WHERE id = 'cov'").Scan(&link))
	require.True(t, link.Valid, "the cover must keep its link to the original")
	assert.Equal(t, "orig", link.String)
}

// TestMigrationChain_DownKeepsCoverLink pins that rolling 000003 back
// keeps the link too: the rollback rebuilds the table as well.
func TestMigrationChain_DownKeepsCoverLink(t *testing.T) {
	db := openChainDB(t)

	require.NoError(t, MigrateToVersion(db, 2))

	_, err := db.ExecContext(context.Background(), `
INSERT INTO team_members (id, name, email) VALUES ('m1', 'Alice', 'a@example.com');
INSERT INTO rota_assignments (id, date, member_id, is_cover, original_assignment_id)
VALUES ('orig', '2026-01-05', 'm1', 0, NULL),
       ('cov',  '2026-01-05', 'm1', 1, 'orig');
`)
	require.NoError(t, err)

	require.NoError(t, MigrateToVersion(db, 3))
	require.NoError(t, MigrateToVersion(db, 2))

	var link sql.NullString
	require.NoError(t, db.QueryRowContext(context.Background(),
		"SELECT original_assignment_id FROM rota_assignments WHERE id = 'cov'").Scan(&link))
	require.True(t, link.Valid, "the cover must keep its link to the original")
	assert.Equal(t, "orig", link.String)
}

// TestMigrationChain_RepairRestoresCoverLink pins the repair migration
// for the installs that 000003 already damaged: a cover whose link was
// nulled is linked back to the assignment of the same date.
func TestMigrationChain_RepairRestoresCoverLink(t *testing.T) {
	db := openChainDB(t)

	require.NoError(t, MigrateToVersion(db, 34))

	_, err := db.ExecContext(context.Background(), `
INSERT INTO team_members (id, name, email) VALUES ('m1', 'Alice', 'a@example.com'), ('m2', 'Bob', 'b@example.com');
INSERT INTO rota_assignments (id, date, member_id, is_cover, original_assignment_id)
VALUES ('orig', '2026-01-05', 'm1', 0, NULL),
       ('cov',  '2026-01-05', 'm2', 1, 'orig');

-- The damage 000003 did: the link is gone, the cover and the
-- original are still there.
UPDATE rota_assignments SET original_assignment_id = NULL WHERE id = 'cov';
`)
	require.NoError(t, err)

	require.NoError(t, MigrateToVersion(db, 35))

	var link sql.NullString
	require.NoError(t, db.QueryRowContext(context.Background(),
		"SELECT original_assignment_id FROM rota_assignments WHERE id = 'cov'").Scan(&link))
	require.True(t, link.Valid, "the repair must restore the link")
	assert.Equal(t, "orig", link.String)
}

// TestMigrationChain_DownKeepsRows walks the whole chain back and
// pins that a rollback never empties a table it is not dropping.
//
// Migration 000026 rebuilt team_members by renaming it and dropping
// the renamed copy. With foreign keys on, the rename rewrote every
// child's foreign key to the old name and the drop cascaded: every
// leave record, assignment, subscription, swap and WFH request was
// gone, and the children's foreign keys pointed at a table that no
// longer existed - which broke every later rename in the chain.
func TestMigrationChain_DownKeepsRows(t *testing.T) {
	db := openChainDB(t)

	require.NoError(t, MigrateToVersion(db, 34))
	seedChainData(t, db)

	type expectation struct {
		table string
		rows  int
	}
	steps := []struct {
		version uint
		expect  []expectation
	}{
		{
			version: 25,
			expect: []expectation{
				{"team_members", 2},
				{"leave_records", 1},
				{"rota_assignments", 2},
				{"calendar_subscriptions", 1},
				{"hat_swaps", 1},
				{"wfh_requests", 1},
				{"wfh_assignment_swaps", 1},
				{"notification_preferences", 1},
			},
		},
		{
			version: 21,
			expect: []expectation{
				{"team_members", 2},
				{"leave_records", 1},
				{"rota_assignments", 2},
				{"calendar_subscriptions", 1},
				{"hat_swaps", 1},
				{"wfh_requests", 1},
				{"notification_preferences", 1},
			},
		},
		{
			version: 12,
			expect: []expectation{
				{"team_members", 2},
				{"leave_records", 1},
				{"rota_assignments", 2},
				{"calendar_subscriptions", 1},
				{"hat_swaps", 1},
				{"wfh_requests", 1},
			},
		},
		{
			version: 6,
			expect: []expectation{
				{"team_members", 2},
				{"leave_records", 1},
				{"rota_assignments", 2},
				{"calendar_subscriptions", 1},
				{"hat_swaps", 1},
			},
		},
		{
			version: 2,
			expect: []expectation{
				{"team_members", 2},
				{"leave_records", 1},
				{"rota_assignments", 2},
				{"calendar_subscriptions", 1},
			},
		},
	}

	for _, step := range steps {
		require.NoError(t, MigrateToVersion(db, step.version),
			"rolling back to v%d must succeed", step.version)
		for _, e := range step.expect {
			assert.Equal(t, e.rows, chainRows(t, db, e.table),
				"v%d: %s must keep its rows", step.version, e.table)
		}

		// The cover keeps its link to the assignment it covers all
		// the way down.
		var link sql.NullString
		require.NoError(t, db.QueryRowContext(context.Background(),
			"SELECT original_assignment_id FROM rota_assignments WHERE id = 'cov'").Scan(&link))
		assert.Equal(t, "orig", link.String, "v%d: the cover keeps its link", step.version)
	}
}

// TestMigrationChain_DownKeepsWFHColumns pins that a rollback keeps
// the columns the migrations before it added.
//
// The rebuilds in 000022 and 000023 restored the table as it looked
// before migration 000012, so they dropped is_recurring (and the
// columns 000022 itself had added) on the way down. The rollback of
// 000012 then failed with "no such column", which left the schema
// dirty and stopped every rollback at v13.
func TestMigrationChain_DownKeepsWFHColumns(t *testing.T) {
	db := openChainDB(t)

	require.NoError(t, MigrateToVersion(db, 34))
	seedChainData(t, db)

	require.NoError(t, MigrateToVersion(db, 21))
	assert.True(t, chainHasColumn(t, db, "wfh_requests", "is_recurring"),
		"v21: wfh_requests keeps is_recurring")
	assert.False(t, chainHasColumn(t, db, "wfh_requests", "is_admin_marked"),
		"v21: wfh_requests drops is_admin_marked")
	assert.True(t, chainHasIndex(t, db, "idx_wfh_requests_recurring"),
		"v21: the recurring index is recreated")

	var recurring int
	require.NoError(t, db.QueryRowContext(context.Background(),
		"SELECT is_recurring FROM wfh_requests WHERE id = 'w1'").Scan(&recurring))
	assert.Equal(t, 1, recurring, "the row keeps is_recurring")

	// The rollback of 000012 drops is_recurring - it must not fail
	// with "no such column" and leave the schema dirty.
	require.NoError(t, MigrateToVersion(db, 11))
	assert.False(t, chainHasColumn(t, db, "wfh_requests", "is_recurring"))
	assert.Equal(t, 1, chainRows(t, db, "wfh_requests"),
		"the row survives the rollback of 000012")

	version, dirty, err := GetMigrationVersion(context.Background(), db)
	require.NoError(t, err)
	assert.Equal(t, uint(11), version)
	assert.False(t, dirty, "a successful rollback must not leave the schema dirty")
}

// TestMigrationChain_DownKeepsIndexes pins that the rebuilds in the
// rollback recreate the indexes the dropped table owned.
//
// Every index is dropped with the table it belongs to, and the
// migration that created it is already applied by the time the
// rollback runs - so nothing ever recreated them.
func TestMigrationChain_DownKeepsIndexes(t *testing.T) {
	t.Run("rota assignments", func(t *testing.T) {
		db := openChainDB(t)
		require.NoError(t, MigrateToVersion(db, 7))
		require.NoError(t, MigrateToVersion(db, 6))
		assert.True(t, chainHasIndex(t, db, "idx_rota_assignments_date"))
		assert.True(t, chainHasIndex(t, db, "idx_rota_assignments_member"))
	})

	t.Run("calendar subscriptions", func(t *testing.T) {
		db := openChainDB(t)
		require.NoError(t, MigrateToVersion(db, 5))
		require.NoError(t, MigrateToVersion(db, 4))
		assert.True(t, chainHasIndex(t, db, "idx_calendar_subscriptions_token"))
	})

	t.Run("calendar subscriptions before the token index", func(t *testing.T) {
		db := openChainDB(t)
		require.NoError(t, MigrateToVersion(db, 4))
		require.NoError(t, MigrateToVersion(db, 3))
		assert.True(t, chainHasIndex(t, db, "idx_calendar_subscriptions_token"))
	})
}

// TestMigrationChain_MemberIDIndexes pins the two member_id indexes
// migration 000044 adds.
//
// leave_records and calendar_subscriptions were the only two tables
// read by member_id without an index on it — the read scanned every
// row, while leave_proposals, rota_assignments and wfh_requests all
// had one.
func TestMigrationChain_MemberIDIndexes(t *testing.T) {
	db := openChainDB(t)

	require.NoError(t, MigrateToVersion(db, 43))
	assert.False(t, chainHasIndex(t, db, "idx_leave_records_member"),
		"the index does not exist before the migration")
	assert.False(t, chainHasIndex(t, db, "idx_calendar_subscriptions_member"))

	require.NoError(t, MigrateToVersion(db, 44))
	assert.True(t, chainHasIndex(t, db, "idx_leave_records_member"))
	assert.True(t, chainHasIndex(t, db, "idx_calendar_subscriptions_member"))

	// And the rollback takes them away again.
	require.NoError(t, MigrateToVersion(db, 43))
	assert.False(t, chainHasIndex(t, db, "idx_leave_records_member"))
	assert.False(t, chainHasIndex(t, db, "idx_calendar_subscriptions_member"))
}
