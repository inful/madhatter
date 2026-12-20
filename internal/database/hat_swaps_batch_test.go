package database

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingDBTX counts the statements the sqlc layer runs. The
// database package's own *sql.DB does not report a query count, so
// the counter sits on the layer the enrichment talks to.
type countingDBTX struct {
	sqlc.DBTX
	count atomic.Int64
}

func (c *countingDBTX) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	c.count.Add(1)
	return c.DBTX.QueryContext(ctx, query, args...)
}

func (c *countingDBTX) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	c.count.Add(1)
	return c.DBTX.QueryRowContext(ctx, query, args...)
}

// TestGetEnrichedSwaps_LoadsTheMembersAndAssignmentsInOneQueryEach
// pins that the enrichment asks the database once per side, not once
// per id.
//
// The doc comment promised a batch load, but the code asked for every
// member and every assignment on its own: two queries per swap. The
// dashboard's per-day tooltip calls it for every swapped day cell, so
// the swaps page cost five queries for each of them.
func TestGetEnrichedSwaps_LoadsTheMembersAndAssignmentsInOneQueryEach(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	carolID, err := db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	aliceDay, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobDay, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 7).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)
	bobDay2, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 14).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)
	carolDay, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 21).Format("2006-01-02"), carolID, false, nil)
	require.NoError(t, err)

	swap1, err := db.CreateHatSwap(ctx, aliceDay, bobDay, aliceID, bobID)
	require.NoError(t, err)
	swap2, err := db.CreateHatSwap(ctx, bobDay2, carolDay, bobID, carolID)
	require.NoError(t, err)

	// The same database, seen through a counter.
	counting := &countingDBTX{DBTX: db.db}
	counted := &DB{queries: sqlc.New(counting), db: db.db}

	swaps, err := counted.GetSwapsForMember(ctx, bobID)
	require.NoError(t, err)
	require.Len(t, swaps, 2)

	counting.count.Store(0)
	enriched, err := counted.GetEnrichedSwaps(ctx, swaps)
	require.NoError(t, err)

	queries := counting.count.Load()
	assert.LessOrEqual(t, queries, int64(2),
		"the enrichment must load the members and the assignments in one query each, took %d", queries)

	// The enrichment still fills the names and the dates in.
	byID := make(map[string]HatSwap, len(enriched))
	for _, swap := range enriched {
		byID[swap.ID] = swap
	}

	first := byID[swap1]
	assert.Equal(t, "Alice", first.RequesterName)
	assert.Equal(t, "Bob", first.TargetName)
	assert.Equal(t, baseDate.Format("2006-01-02"), first.RequesterDate)
	assert.Equal(t, baseDate.AddDate(0, 0, 7).Format("2006-01-02"), first.TargetDate)

	second := byID[swap2]
	assert.Equal(t, "Bob", second.RequesterName)
	assert.Equal(t, "Carol", second.TargetName)
	assert.Equal(t, baseDate.AddDate(0, 0, 14).Format("2006-01-02"), second.RequesterDate)
	assert.Equal(t, baseDate.AddDate(0, 0, 21).Format("2006-01-02"), second.TargetDate)
}
