package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLeaveProposalApprove_RefusesARangeTheRulesRefuse pins that the
// approval checks the range rules.
//
// A request that sat in the queue while the rules moved — or one
// filed before the backdate bound existed — was approved with a range
// the rules now refuse, and the fill wrote rota rows for days outside
// the rota's window. The approval checks the rules again, and a
// refused range is a conflict: the request stays in the queue.
func TestLeaveProposalApprove_RefusesARangeTheRulesRefuse(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// A request that starts past the planning horizon.
	start := time.Now().UTC().AddDate(0, 24, 0).Format("2006-01-02")
	end := time.Now().UTC().AddDate(0, 24, 2).Format("2006-01-02")
	proposalID, err := db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  aliceID,
		StartDate: start,
		EndDate:   end,
		LeaveType: database.LeaveTypeLeave,
		Status:    database.LeaveProposalStatusProposed,
	})
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/proposals/"+proposalID+"/approve", nil)
	req = withUser(req, "admin@example.com", "Admin", true)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", proposalID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))
	rr := httptest.NewRecorder()
	h.handleLeaveProposalApprove(rr, req)

	require.Equal(t, http.StatusConflict, rr.Code,
		"a range the rules refuse is a conflict, not an approval (body %q)", rr.Body.String())

	// The request is untouched: it is still waiting for an answer,
	// and no leave row was written.
	row, err := db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	assert.Equal(t, database.LeaveProposalStatusProposed, row.Status,
		"the request must stay in the queue")

	leaves, err := db.GetLeaveRecords(ctx)
	require.NoError(t, err)
	assert.Empty(t, leaves, "no leave row may be written for a refused range")
}

// TestGetUpcomingPresence_WindowReachesTheTenthBusinessDay pins that
// the presence window follows the tenth business day.
//
// The window used to be a fixed number of calendar days. Over a
// shutdown the tenth business day falls past it — and the days it
// reaches carried no data, so a member who was away was drawn as
// on-site.
func TestGetUpcomingPresence_WindowReachesTheTenthBusinessDay(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// A shutdown: the first three weeks are closed.
	start := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC) // a Monday
	shutdownEnd := start.AddDate(0, 0, 21)
	h.holidayChecker = func(d time.Time) bool {
		return !d.Before(start) && d.Before(shutdownEnd)
	}

	// The tenth business day after the shutdown: 26 January is the
	// first, and 6 February the tenth.
	tenth := time.Date(2026, 2, 6, 0, 0, 0, 0, time.UTC)
	_, err = db.CreateLeaveRecord(ctx, aliceID,
		tenth.Format("2006-01-02"), tenth.Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)

	members, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)

	presence, err := h.getUpcomingPresenceFrom(ctx, start, members)
	require.NoError(t, err)
	require.Len(t, presence, weekDaysCount, "the matrix shows ten business days")

	last := presence[len(presence)-1]
	assert.Equal(t, tenth.Format("2006-01-02"), last.DateISO,
		"the last column is the tenth business day")
	require.Len(t, last.Away, 1,
		"the member who is away on the tenth business day must be away in the matrix")
	assert.Equal(t, aliceID, last.Away[0].Member.ID)
}
