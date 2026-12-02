package database

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUpsertR1RotationState_ReplacesTheRow pins the single-row
// contract of r1_rotation_state: the write replaces the previous
// state instead of appending a row, and the read returns that row.
//
// Before migration 000030 the table had no key, so "INSERT OR
// REPLACE" appended a row on every call and the keyless read
// ("SELECT ... LIMIT 1", no ORDER BY) returned the OLDEST row. The R1
// anchor was therefore frozen at the first state ever written, and
// the table grew without bound.
func TestUpsertR1RotationState_ReplacesTheRow(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	first := time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC)
	second := time.Date(2024, 1, 16, 0, 0, 0, 0, time.UTC)

	require.NoError(t, db.UpsertR1RotationState(ctx, first, 3))
	require.NoError(t, db.UpsertR1RotationState(ctx, second, 4))

	date, index, err := db.GetR1RotationState(ctx)
	require.NoError(t, err)
	assert.Equal(t, second, date.UTC(), "the read must return the newest state, not the oldest")
	assert.Equal(t, 4, index)

	rows, err := db.QueryContext(ctx, "SELECT COUNT(*) FROM r1_rotation_state")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	require.True(t, rows.Next())
	var count int
	require.NoError(t, rows.Scan(&count))
	assert.Equal(t, 1, count, "the state table holds exactly one row")
}

// TestGetR1RotationState_NoRows pins the fresh-database case: the
// engine treats sql.ErrNoRows as "no state yet" and starts the
// rotation at index 0.
func TestGetR1RotationState_NoRows(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	_, _, err := db.GetR1RotationState(context.Background())
	require.ErrorIs(t, err, sql.ErrNoRows, "a fresh database has no R1 state yet")
}
