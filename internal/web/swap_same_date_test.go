package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSwapValidationErrorMessage_SameDate pins the message the swaps
// page shows for a swap that names two rows on the same date.
func TestSwapValidationErrorMessage_SameDate(t *testing.T) {
	msg := swapValidationErrorMessage(database.ErrSwapSameDate)
	assert.Contains(t, msg, "different day")
}

// TestHandleSwaps_Post_SameDate_ShowsError pins the same guard at the
// handler: the page explains the swap instead of creating it.
//
// The swaps page offers every other member's future rows, unfiltered
// by date, so the two rows of one day were both selectable.
func TestHandleSwaps_Post_SameDate_ShowsError(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// One day, two rows: Alice's original and Bob's cover.
	date := "2099-01-05"
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, date, aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, date, bobID, true, nil)
	require.NoError(t, err)

	form := url.Values{
		"requester_assignment_id": {aliceAssignmentID},
		"target_assignment_id":    {bobAssignmentID},
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/swaps", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", false)
	w := httptest.NewRecorder()

	h := newSwapHandler(t, db)
	h.handleSwaps(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "different day")

	// No swap was written.
	swaps, err := db.GetSwapsForMember(ctx, aliceID)
	require.NoError(t, err)
	assert.Empty(t, swaps)
}
