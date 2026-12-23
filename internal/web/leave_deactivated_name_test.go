package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLeaveManagement_NamesADeactivatedMember pins that a leave row
// still names the colleague it belongs to after they have left.
//
// The name map was built from the ACTIVE members, so a leave of a
// colleague an admin deactivated read "Unknown" — the row looked
// like it belonged to nobody, and the admin could not tell whose
// absence it was.
func TestLeaveManagement_NamesADeactivatedMember(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	end := time.Now().UTC().AddDate(0, 1, 2).Format("2006-01-02")
	_, err = db.CreateLeaveRecord(ctx, aliceID, start, end, "leave")
	require.NoError(t, err)

	// Alice leaves the team; their leave rows stay.
	require.NoError(t, db.GetQueries().DeactivateTeamMember(ctx, aliceID))

	rec := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/manage", nil)
	rec = withUser(rec, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleLeaveManagement(rr, rec)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	assert.Contains(t, body, "Alice", "the leave row must name its member")
	assert.NotContains(t, body, "Unknown", "the leave row must not read as if it belonged to nobody")
}
