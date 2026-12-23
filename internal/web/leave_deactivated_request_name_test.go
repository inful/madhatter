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

// seedDeactivatedProposer adds a team member, files a leave request
// for them, and then deactivates them — the colleague who left the
// team with a request still waiting for a decision.
func seedDeactivatedProposer(t *testing.T, ctx context.Context, db *database.DB) {
	t.Helper()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	end := time.Now().UTC().AddDate(0, 1, 2).Format("2006-01-02")
	_, err = db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  aliceID,
		StartDate: start,
		EndDate:   end,
		LeaveType: database.LeaveTypeLeave,
		Status:    database.LeaveProposalStatusProposed,
	})
	require.NoError(t, err)

	// Alice leaves the team; their request stays.
	require.NoError(t, db.GetQueries().DeactivateTeamMember(ctx, aliceID))
}

// TestLeaveRequests_NamesADeactivatedMember pins that a request
// still names the colleague who filed it after they have left.
//
// The name map is shared by the requests page, the approval queue and
// the leave page's pending list, and it was built from the ACTIVE
// members — so a request of a colleague an admin deactivated read
// with no name at all. The thirteenth audit fixed the map on the
// leave page's leave rows; these three readers were left out.
func TestLeaveRequests_NamesADeactivatedMember(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	seedDeactivatedProposer(t, ctx, db)

	rec := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests", nil)
	rec = withUser(rec, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleLeaveRequests(rr, rec)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	assert.Contains(t, rr.Body.String(), "Alice",
		"the request must name the colleague who filed it")
}

// TestLeaveProposalQueue_NamesADeactivatedMember pins the same for
// the admin's approval queue: the admin is deciding a request, and
// has to know whose it is.
func TestLeaveProposalQueue_NamesADeactivatedMember(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	seedDeactivatedProposer(t, ctx, db)

	rec := httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin/leave/queue", nil)
	rec = withUser(rec, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalQueue(rr, rec)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	assert.Contains(t, rr.Body.String(), "Alice",
		"the queue must name the colleague the request belongs to")
}
