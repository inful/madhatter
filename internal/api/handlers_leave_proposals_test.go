package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sessionCookieFor returns the session cookie of a user, so a raw
// HTTP request can carry it.
func sessionCookieFor(t *testing.T, server *Server, email string) *http.Cookie {
	t.Helper()

	token := sessionTokenFor(t, server, email, false)
	return &http.Cookie{Name: "session_token", Value: token, Path: "/", HttpOnly: true, Secure: false, SameSite: http.SameSiteLaxMode} //nolint:gosec // G124 false positive: cookie has all required security attributes
}

// fileLeaveProposal files a leave request for a member and returns its
// id.
func fileLeaveProposal(t *testing.T, server *Server, email, memberID string) string {
	t.Helper()

	callerCtx := memberSessionContext(t, server, email, false)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")

	input := &ReportLeaveInput{}
	input.Body.MemberID = memberID
	input.Body.StartDate = start
	input.Body.EndDate = start

	resp, err := server.handleReportLeave(callerCtx, input)
	require.NoError(t, err)
	require.NotEmpty(t, resp.Body.ProposalID)

	return resp.Body.ProposalID
}

// TestLeaveProposalAPI_ListShowsTheCallersOwnRequests pins that a
// member sees their own requests through the API.
//
// The API could file a request but never see it: the requests page
// showed the team and the API showed nothing, so a script that filed
// a request never saw it again.
func TestLeaveProposalAPI_ListShowsTheCallersOwnRequests(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	aliceProposal := fileLeaveProposal(t, server, "alice@example.com", aliceID)
	bobProposal := fileLeaveProposal(t, server, "bob@example.com", bobID)

	w := doJSONRequest(t, server, http.MethodGet, "/api/v1/leave/proposals", nil, nil,
		[]*http.Cookie{sessionCookieFor(t, server, "alice@example.com")})
	require.Equal(t, http.StatusOK, w.Code, "body %q", w.Body.String())

	var body struct {
		Proposals []database.LeaveProposal `json:"proposals"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))

	require.Len(t, body.Proposals, 1, "the caller must see their own requests only")
	assert.Equal(t, aliceProposal, body.Proposals[0].ID)
	assert.Equal(t, aliceID, body.Proposals[0].MemberID)
	assert.NotEqual(t, bobProposal, body.Proposals[0].ID,
		"another member's request must not be in the list")
}

// TestLeaveProposalAPI_CancelOwnRequest pins that a member can
// withdraw their own request.
//
// The API had no verb for it: a member who changed their mind could
// only wait for an admin to deny the request.
func TestLeaveProposalAPI_CancelOwnRequest(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	proposalID := fileLeaveProposal(t, server, "alice@example.com", aliceID)

	w := doJSONRequest(t, server, http.MethodPost, "/api/v1/leave/proposals/"+proposalID+"/cancel",
		nil, nil, []*http.Cookie{sessionCookieFor(t, server, "alice@example.com")})
	require.Equal(t, http.StatusOK, w.Code, "body %q", w.Body.String())

	proposal, err := server.db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	assert.Equal(t, database.LeaveProposalStatusCancelled, proposal.Status,
		"the request must be withdrawn")
}

// TestLeaveProposalAPI_CancelAnotherMembersRequestAnswers403 pins
// that a member cannot withdraw somebody else's request.
//
// The refusal is on the row, not on the path: a crafted id must not
// reach the write.
func TestLeaveProposalAPI_CancelAnotherMembersRequestAnswers403(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	proposalID := fileLeaveProposal(t, server, "alice@example.com", aliceID)

	w := doJSONRequest(t, server, http.MethodPost, "/api/v1/leave/proposals/"+proposalID+"/cancel",
		nil, nil, []*http.Cookie{sessionCookieFor(t, server, "bob@example.com")})
	require.Equal(t, http.StatusForbidden, w.Code, "body %q", w.Body.String())

	proposal, err := server.db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	assert.Equal(t, database.LeaveProposalStatusProposed, proposal.Status,
		"another member's request must be left alone")
}

// TestLeaveProposalAPI_CancelADecidedRequestAnswers409 pins that a
// request that is not pending any more cannot be withdrawn.
func TestLeaveProposalAPI_CancelADecidedRequestAnswers409(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	proposalID := fileLeaveProposal(t, server, "alice@example.com", aliceID)

	// The decision names the admin who made it, and that id has to
	// be a real user.
	adminCtx := memberSessionContext(t, server, "admin@example.com", true)
	admin, ok := auth.GetUserFromContext(adminCtx)
	require.True(t, ok)

	_, err = server.db.ApproveLeaveProposal(ctx, proposalID, admin.UserID)
	require.NoError(t, err)

	w := doJSONRequest(t, server, http.MethodPost, "/api/v1/leave/proposals/"+proposalID+"/cancel",
		nil, nil, []*http.Cookie{sessionCookieFor(t, server, "alice@example.com")})
	require.Equal(t, http.StatusConflict, w.Code, "body %q", w.Body.String())

	proposal, err := server.db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	assert.Equal(t, database.LeaveProposalStatusApproved, proposal.Status,
		"a decided request must keep its decision")
}

// TestLeaveProposalAPI_AcceptsABearerToken pins that the two
// endpoints take a bearer token like the other leave routes.
//
// A script that files a request has no session cookie, so the
// endpoints it needs most are the ones a script must be able to
// reach.
func TestLeaveProposalAPI_AcceptsABearerToken(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	proposalID := fileLeaveProposal(t, server, "alice@example.com", aliceID)

	bearer := generateBearerToken(t, server, sessionCookieFor(t, server, "alice@example.com"), "script")
	require.NotEmpty(t, bearer)

	w := doJSONRequest(t, server, http.MethodGet, "/api/v1/leave/proposals", nil,
		map[string]string{"Authorization": "Bearer " + bearer}, nil)
	require.Equal(t, http.StatusOK, w.Code, "body %q", w.Body.String())

	w = doJSONRequest(t, server, http.MethodPost, "/api/v1/leave/proposals/"+proposalID+"/cancel",
		nil, map[string]string{"Authorization": "Bearer " + bearer}, nil)
	require.Equal(t, http.StatusOK, w.Code, "body %q", w.Body.String())
}
