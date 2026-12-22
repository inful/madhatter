package database

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestMigrationChain_CoverRotationMemberAnchor pins migration 000042.
//
// The R2 cover rotation gains the member it follows (the member list
// is alphabetical, so a slot anchor shifts when somebody joins), and
// the write-only ReassignCovers checkpoint columns go with it.
//
// The columns are dropped on a table that holds a row: the DROP has to
// work on a live database, not only on an empty one.
func TestMigrationChain_CoverRotationMemberAnchor(t *testing.T) {
	db := openChainDB(t)
	ctx := context.Background()

	// Up to 41: the shape before the change.
	require.NoError(t, MigrateToVersion(db, 41))
	_, err := db.ExecContext(ctx, `
INSERT INTO cover_rotation_state (id, last_date, last_index, last_reassign_date, last_reassign_index)
VALUES (1, '2026-01-15', 2, '2026-01-15', 3)`)
	require.NoError(t, err)

	// Up to 42.
	require.NoError(t, MigrateToVersion(db, 42))

	require.True(t, chainHasColumn(t, db, "cover_rotation_state", "last_member_id"),
		"the rotation must be able to remember the member who covered")
	require.False(t, chainHasColumn(t, db, "cover_rotation_state", "last_reassign_date"),
		"the write-only reassign checkpoint goes")
	require.False(t, chainHasColumn(t, db, "cover_rotation_state", "last_reassign_index"),
		"the write-only reassign checkpoint goes")

	// The row survived the drop.
	require.Equal(t, 1, chainRows(t, db, "cover_rotation_state"))

	// The state the rotation reads is still there.
	var lastIndex int
	require.NoError(t, db.QueryRowContext(ctx,
		"SELECT last_index FROM cover_rotation_state WHERE id = 1").Scan(&lastIndex))
	require.Equal(t, 2, lastIndex)

	// Down: the checkpoint columns come back.
	require.NoError(t, MigrateToVersion(db, 41))
	require.True(t, chainHasColumn(t, db, "cover_rotation_state", "last_reassign_date"))
	require.False(t, chainHasColumn(t, db, "cover_rotation_state", "last_member_id"))
	require.Equal(t, 1, chainRows(t, db, "cover_rotation_state"))
}
