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

// TestHandleSwaps_ShowsOnlyRecentSwaps pins that the swaps page does
// not re-render a member's whole swap history on every visit.
//
// The page showed every swap the member was ever in, including every
// rejected and cancelled row, and nothing ever removes those rows.
func TestHandleSwaps_ShowsOnlyRecentSwaps(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	h := newSwapHandler(t, db)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	seedSchedule(t, db)

	aliceAssignments, err := db.GetFutureAssignmentsForMember(ctx, aliceID)
	require.NoError(t, err)
	require.NotEmpty(t, aliceAssignments)
	bobAssignments, err := db.GetFutureAssignmentsForMember(ctx, bobID)
	require.NoError(t, err)
	require.NotEmpty(t, bobAssignments)

	// A swap from last week: inside the window.
	recent, err := db.CreateHatSwap(ctx,
		aliceAssignments[0].ID, bobAssignments[0].ID, aliceID, bobID)
	require.NoError(t, err)

	// A swap from two years ago: outside it.
	old, err := db.CreateHatSwap(ctx,
		aliceAssignments[1].ID, bobAssignments[1].ID, aliceID, bobID)
	require.NoError(t, err)
	backdateSwap(t, db, old, time.Now().UTC().AddDate(-2, 0, 0))

	rec := httptest.NewRequestWithContext(ctx, http.MethodGet, "/swaps", nil)
	rec = withUser(rec, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleSwaps(rr, rec)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	assert.Contains(t, body, recent, "the recent swap must be on the page")
	assert.NotContains(t, body, old, "the old swap must not be on the page")
}

// TestHandleSwaps_FromShowsOlderSwaps pins that the older history is
// still reachable: ?from= moves the window's start.
func TestHandleSwaps_FromShowsOlderSwaps(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	h := newSwapHandler(t, db)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	seedSchedule(t, db)

	aliceAssignments, err := db.GetFutureAssignmentsForMember(ctx, aliceID)
	require.NoError(t, err)
	require.NotEmpty(t, aliceAssignments)
	bobAssignments, err := db.GetFutureAssignmentsForMember(ctx, bobID)
	require.NoError(t, err)
	require.NotEmpty(t, bobAssignments)

	old, err := db.CreateHatSwap(ctx,
		aliceAssignments[0].ID, bobAssignments[0].ID, aliceID, bobID)
	require.NoError(t, err)
	backdateSwap(t, db, old, time.Now().UTC().AddDate(-2, 0, 0))

	rec := httptest.NewRequestWithContext(ctx, http.MethodGet,
		"/swaps?from="+time.Now().UTC().AddDate(-3, 0, 0).Format("2006-01-02"), nil)
	rec = withUser(rec, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleSwaps(rr, rec)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	assert.Contains(t, rr.Body.String(), old, "the older swap must be reachable with ?from=")
}

// backdateSwap sets a swap's creation date, so a test can put one in
// the past. The column is the database's to fill, so a swap cannot be
// filed with a date of its own.
func backdateSwap(t *testing.T, db *database.DB, swapID string, when time.Time) {
	t.Helper()
	_, err := db.ExecContext(context.Background(),
		"UPDATE hat_swaps SET created_at = ? WHERE id = ?",
		when.Format("2006-01-02 15:04:05"), swapID)
	require.NoError(t, err)
}
