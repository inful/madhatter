package web

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/require"
)

// decidedProposal moves a request to a decided status.
func decidedProposal(t *testing.T, db *database.DB, proposalID, status, adminID string) {
	t.Helper()

	require.NoError(t, db.TransitionLeaveProposal(context.Background(), proposalID,
		database.LeaveProposalStatusProposed, status, adminID, "we need cover that week"))
}

// TestLeaveRequests_CountsDescribeTheWholeQueue pins that the
// summary counts the whole queue, not the rows the page's filter
// left.
//
// The banner says how many requests are waiting, approved and
// declined. It counted the FILTERED rows, so a reader who filtered
// to "withdrawn" was told there were no requests waiting for a
// decision while five withdrawn requests sat below the sentence.
func TestLeaveRequests_CountsDescribeTheWholeQueue(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	admin, err := db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "admin-1",
		Email:      "admin@example.com",
		Name:       "Ada Admin",
		Provider:   "test",
		ProviderID: "admin-1",
		IsAdmin:    sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)

	// One request waiting for a decision, one approved.
	pending := createTestProposal(t, db, aliceID, "2027-03-01", "2027-03-02")
	approved := createTestProposal(t, db, aliceID, "2027-04-01", "2027-04-02")
	decidedProposal(t, db, approved, database.LeaveProposalStatusApproved, admin.ID)
	_ = pending

	// Act — the reader filters the list to the approved requests.
	req := httptest.NewRequestWithContext(ctx, http.MethodGet,
		"/leave/requests?status="+database.LeaveProposalStatusApproved, nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveRequests(rr, req)

	// Assert — the counts still describe the whole queue.
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	// The banner's own sentence: the counts describe the whole queue,
	// not the rows the filter left.
	require.Contains(t, body,
		"whatever became of it. 1 waiting for a decision, 1 approved, 0 declined.",
		"the counts must describe the queue, not the filtered list")
}

// TestLeaveRequests_ListsEveryRequest lists every request, whoever
// asked for it.
func TestLeaveRequests_ListsEveryRequest(t *testing.T) {
	// Arrange — one request in each status.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	admin, err := db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "admin-1",
		Email:      "admin@example.com",
		Name:       "Ada Admin",
		Provider:   "test",
		ProviderID: "admin-1",
		IsAdmin:    sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)

	pending := createTestProposal(t, db, aliceID, "2027-03-01", "2027-03-02")
	approved := createTestProposal(t, db, bobID, "2027-04-01", "2027-04-02")
	decidedProposal(t, db, approved, database.LeaveProposalStatusApproved, admin.ID)

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveRequests(rr, req)

	// Assert — every request is listed, whoever asked for it.
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	require.Contains(t, body, "2027-03-01", "the pending request should be listed")
	require.Contains(t, body, "2027-04-01", "the approved request should be listed")
	require.Contains(t, body, "Alice")
	require.Contains(t, body, "Bob")
	_ = pending
	_ = approved
}

func TestLeaveRequests_ShowsTheDecision(t *testing.T) {
	// Arrange — a decided request.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	admin, err := db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "admin-1",
		Email:      "admin@example.com",
		Name:       "Ada Admin",
		Provider:   "test",
		ProviderID: "admin-1",
		IsAdmin:    sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)

	approved := createTestProposal(t, db, aliceID, "2027-04-01", "2027-04-02")
	decidedProposal(t, db, approved, database.LeaveProposalStatusApproved, admin.ID)

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveRequests(rr, req)

	// Assert — the decision and who made it are on the page.
	body := rr.Body.String()
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	require.Contains(t, body, "Ada Admin", "who decided it should be named")
	require.Contains(t, body, "approved")
}

func TestLeaveRequests_HidesTheFreeTextFromOtherMembers(t *testing.T) {
	// Arrange — a request with a decline reason.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	admin, err := db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "admin-1",
		Email:      "admin@example.com",
		Name:       "Ada Admin",
		Provider:   "test",
		ProviderID: "admin-1",
		IsAdmin:    sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)

	proposalID, err := db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  aliceID,
		StartDate: "2027-04-01",
		EndDate:   "2027-04-02",
	})
	require.NoError(t, err)
	decidedProposal(t, db, proposalID, database.LeaveProposalStatusDenied, admin.ID)

	// Act — as another member.
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests", nil)
	req = withUser(req, "bob@example.com", "Bob", false)
	rr := httptest.NewRecorder()
	h.handleLeaveRequests(rr, req)

	// Assert — the dates are visible, the free text is not.
	body := rr.Body.String()
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	require.Contains(t, body, "2027-04-01")
	require.NotContains(t, body, "we need cover that week",
		"the admin's reason is not for the whole team")

	// The requester sees their own note and the reason they were given.
	req = httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr = httptest.NewRecorder()
	h.handleLeaveRequests(rr, req)
	require.Contains(t, rr.Body.String(), "we need cover that week")

	// So does an admin.
	req = httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests", nil)
	req = withUser(req, "admin@example.com", "Ada Admin", true)
	rr = httptest.NewRecorder()
	h.handleLeaveRequests(rr, req)
	require.Contains(t, rr.Body.String(), "we need cover that week")
}

func TestLeaveRequests_FiltersByStatus(t *testing.T) {
	// Arrange — one decided request and one still pending.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	admin, err := db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "admin-1",
		Email:      "admin@example.com",
		Name:       "Ada Admin",
		Provider:   "test",
		ProviderID: "admin-1",
		IsAdmin:    sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)

	pending := createTestProposal(t, db, aliceID, "2027-05-01", "2027-05-02")
	approved := createTestProposal(t, db, aliceID, "2027-06-01", "2027-06-02")
	decidedProposal(t, db, approved, database.LeaveProposalStatusApproved, admin.ID)

	// Act — only the decided ones.
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests?status=approved", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveRequests(rr, req)

	// Assert
	body := rr.Body.String()
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	require.Contains(t, body, "2027-06-01", "the approved request should be listed")
	require.NotContains(t, body, "request-"+pending, "the pending request is filtered out")
	_ = approved
	_ = pending
}

func TestLeaveRequests_RequiresASession(t *testing.T) {
	// Arrange — a raw request with no session.
	ctx := context.Background()
	_, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests", nil)
	rr := httptest.NewRecorder()
	h.handleLeaveRequests(rr, req)

	// Assert
	require.Equal(t, http.StatusUnauthorized, rr.Code)
}

func TestLeaveRequests_SortsNewestFirst(t *testing.T) {
	// Arrange — two requests, one after the other.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	older := createTestProposal(t, db, aliceID, "2027-01-05", "2027-01-06")
	newer := createTestProposal(t, db, aliceID, "2027-09-05", "2027-09-06")

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveRequests(rr, req)

	// Assert — the later request is listed first. The chart above the
	// list runs in date order, so the list's order is checked inside
	// the table.
	body := rr.Body.String()
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	rows := leaveRequestRows(body)
	require.Less(t, indexOf(rows, "2027-09-05"), indexOf(rows, "2027-01-05"),
		"the request that starts later comes first")
	_ = newer
	_ = older
}

// indexOf is the position of a substring, or -1.
func indexOf(haystack, needle string) int {
	return strings.Index(haystack, needle)
}

// leaveRequestRows is the part of the page with the requests table.
func leaveRequestRows(body string) string {
	_, after, found := strings.Cut(body,
		`<table class="table is-fullwidth is-hoverable leave-requests-table">`)
	if !found {
		return body
	}
	return after
}
