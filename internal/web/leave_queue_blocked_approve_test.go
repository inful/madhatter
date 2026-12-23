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

// TestLeaveQueue_RefusesToOfferApproveForARangeTheRulesRefuse pins
// that the queue's Approve button is off for a request the range
// rules refuse.
//
// The approval checks the rules again when it is made, so a request
// whose range they refuse — one that sat in the queue while the
// horizon moved — answers the click with a conflict. The admin was
// offered a button that could not work.
func TestLeaveQueue_RefusesToOfferApproveForARangeTheRulesRefuse(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// A request that starts past the planning horizon.
	start := time.Now().UTC().AddDate(0, 24, 0).Format("2006-01-02")
	end := time.Now().UTC().AddDate(0, 24, 2).Format("2006-01-02")
	_, err = db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  aliceID,
		StartDate: start,
		EndDate:   end,
		LeaveType: database.LeaveTypeLeave,
		Status:    database.LeaveProposalStatusProposed,
	})
	require.NoError(t, err)

	rec := httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin/leave/queue", nil)
	rec = withUser(rec, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalQueue(rr, rec)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	assert.Contains(t, body, "This request cannot be approved",
		"the admin must be told why the request cannot be approved")
	assert.Contains(t, body, `class="button is-primary" disabled`,
		"the Approve button must be off for a range the rules refuse")
}
