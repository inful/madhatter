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

// TestHandleLeaveRequests_ShowsOnlyRecentRequests pins that the
// requests page does not grow without bound.
//
// The page is the one every member of the team visits, and it
// rendered every request the team has ever filed: at twenty people
// filing two requests a year that is forty rows a year, never
// removed — two hundred rows after five years, six hundred after
// fifteen. The page now shows the requests from the last year, and
// the older ones are reachable with ?from=.
func TestHandleLeaveRequests_ShowsOnlyRecentRequests(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// A request from last week: inside the window.
	recent, err := db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  aliceID,
		StartDate: time.Now().UTC().AddDate(0, 0, -7).Format("2006-01-02"),
		EndDate:   time.Now().UTC().AddDate(0, 0, -7).Format("2006-01-02"),
		LeaveType: database.LeaveTypeLeave,
	})
	require.NoError(t, err)

	// A request from two years ago: outside it.
	old, err := db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  aliceID,
		StartDate: time.Now().UTC().AddDate(-2, 0, 0).Format("2006-01-02"),
		EndDate:   time.Now().UTC().AddDate(-2, 0, 0).Format("2006-01-02"),
		LeaveType: database.LeaveTypeLeave,
	})
	require.NoError(t, err)

	rec := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests", nil)
	rec = withUser(rec, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveRequests(rr, rec)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	assert.Contains(t, body, recent, "the recent request must be on the page")
	assert.NotContains(t, body, old, "the old request must not be on the page")
}

// TestHandleLeaveRequests_FromShowsOlderRequests pins that the older
// history is still reachable: ?from= moves the window's start.
func TestHandleLeaveRequests_FromShowsOlderRequests(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	old, err := db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  aliceID,
		StartDate: time.Now().UTC().AddDate(-2, 0, 0).Format("2006-01-02"),
		EndDate:   time.Now().UTC().AddDate(-2, 0, 0).Format("2006-01-02"),
		LeaveType: database.LeaveTypeLeave,
	})
	require.NoError(t, err)

	rec := httptest.NewRequestWithContext(ctx, http.MethodGet,
		"/leave/requests?from="+time.Now().UTC().AddDate(-3, 0, 0).Format("2006-01-02"), nil)
	rec = withUser(rec, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveRequests(rr, rec)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	assert.Contains(t, rr.Body.String(), old, "the older request must be reachable with ?from=")
}
