package rota

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestR1RotationState_AdvancesWithTheSchedule pins the R1 anchor
// contract: after a schedule is generated, the R1 state holds the
// LAST date written — the anchor the next day continues from.
//
// Before migration 000030 the state table had no key, so every
// generated day appended a row and the keyless read ("SELECT ...
// LIMIT 1", no ORDER BY) returned the oldest one. The anchor never
// moved: the index for a new day was computed from the first date
// ever written, and the working-day count spanned that whole range
// — so the result depended on which holidays happened to be loaded
// when the day was computed.
func TestR1RotationState_AdvancesWithTheSchedule(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	engine := NewEngine(db)

	startDate := time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC)
	endDate := time.Date(2024, 1, 19, 0, 0, 0, 0, time.UTC)
	require.NoError(t, engine.GenerateSchedule(ctx, startDate, endDate))

	date, _, memberID, err := db.GetR1RotationState(ctx)
	require.NoError(t, err)
	assert.Equal(t, time.Date(2024, 1, 19, 0, 0, 0, 0, time.UTC), date.UTC(),
		"the R1 anchor must be the last date written, not the first")
	require.NotEmpty(t, memberID,
		"the anchor must remember who was on duty, not only their slot")

	rows, err := db.QueryContext(ctx, "SELECT COUNT(*) FROM r1_rotation_state")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	require.True(t, rows.Next())
	var count int
	require.NoError(t, rows.Scan(&count))
	assert.Equal(t, 1, count, "the state table holds one row, not one per generated day")
}
