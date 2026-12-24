package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHandleSwaps_AnExpiredSwapIsShownAsCancelled pins that a swap
// whose day has passed is shown as cancelled.
//
// The page used to cancel the expired swaps BEFORE it read anything,
// so every visit took the database's single write lock for an UPDATE
// that almost always matched nothing. It looks first now, and writes
// only when there is something to cancel.
func TestHandleSwaps_AnExpiredSwapIsShownAsCancelled(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// A swap of days that have passed. The rota carries one original
	// assignment per day, so the two days differ.
	past := time.Now().UTC().AddDate(0, 0, -3).Format("2006-01-02")
	pastToo := time.Now().UTC().AddDate(0, 0, -4).Format("2006-01-02")
	aliceDay, err := db.CreateRotaAssignment(ctx, past, aliceID, false, nil)
	require.NoError(t, err)
	bobDay, err := db.CreateRotaAssignment(ctx, pastToo, bobID, false, nil)
	require.NoError(t, err)
	swapID, err := db.CreateHatSwap(ctx, aliceDay, bobDay, aliceID, bobID)
	require.NoError(t, err)

	h := newSwapHandler(t, db)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/swaps", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	w := httptest.NewRecorder()

	h.handleSwaps(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())

	// The swap is cancelled — on the page and on disk.
	swap, err := db.GetHatSwapByID(ctx, swapID)
	require.NoError(t, err)
	assert.Equal(t, database.SwapStatusCancelled, swap.Status,
		"a swap whose day has passed must be cancelled")
	assert.Contains(t, w.Body.String(), "Withdrawn",
		"the page must show the expired swap as withdrawn")
}
