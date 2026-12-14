package api

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// memberSessionContext builds a context with a session for a
// non-admin user whose email matches a team member.
func memberSessionContext(t *testing.T, server *Server, email string, isAdmin bool) context.Context {
	t.Helper()

	ctx := context.Background()
	user, err := server.db.GetQueries().GetUserByEmail(ctx, email)
	if err != nil {
		admin := sql.NullInt64{}
		if isAdmin {
			admin = sql.NullInt64{Int64: 1, Valid: true}
		}
		user, err = server.db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
			ID:         uuid.New().String(),
			Email:      email,
			Name:       email,
			Provider:   "fake",
			ProviderID: email,
			IsAdmin:    admin,
		})
		require.NoError(t, err)
	}

	token, err := server.sessionManager.CreateSession(ctx, user.ID)
	require.NoError(t, err)
	session, err := server.sessionManager.ValidateSession(ctx, token)
	require.NoError(t, err)
	return context.WithValue(ctx, auth.UserContextKey, session)
}

func TestReportLeave_CreatesProposalNotLeave(t *testing.T) {
	// Arrange
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	end := time.Now().UTC().AddDate(0, 1, 2).Format("2006-01-02")

	// Act
	input := &ReportLeaveInput{}
	input.Body.MemberID = aliceID
	input.Body.StartDate = start
	input.Body.EndDate = end
	resp, err := server.handleReportLeave(ctx, input)

	// Assert — a request, not leave.
	require.NoError(t, err)
	assert.NotEmpty(t, resp.Body.ProposalID)
	assert.Equal(t, database.LeaveProposalStatusProposed, resp.Body.Status)

	proposals, err := server.db.ListLeaveProposalsByStatus(ctx, database.LeaveProposalStatusProposed)
	require.NoError(t, err)
	require.Len(t, proposals, 1)
	assert.Equal(t, aliceID, proposals[0].MemberID)
	assert.Equal(t, start, proposals[0].StartDate)

	leaves, err := server.db.GetLeaveRecords(ctx)
	require.NoError(t, err)
	assert.Empty(t, leaves, "a request must not create leave")
}

func TestReportLeave_CoercesMemberIDToCaller(t *testing.T) {
	// Arrange — a non-admin files a request with somebody else's id.
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	_, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	aliceCtx := memberSessionContext(t, server, "alice@example.com", false)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")

	// Act
	input := &ReportLeaveInput{}
	input.Body.MemberID = bobID
	input.Body.StartDate = start
	input.Body.EndDate = start
	resp, err := server.handleReportLeave(aliceCtx, input)

	// Assert — the request is Alice's, not Bob's.
	require.NoError(t, err)
	assert.NotEmpty(t, resp.Body.ProposalID)

	proposals, err := server.db.ListLeaveProposalsByStatus(ctx, database.LeaveProposalStatusProposed)
	require.NoError(t, err)
	require.Len(t, proposals, 1)
	assert.NotEqual(t, bobID, proposals[0].MemberID,
		"a non-admin must not file a request for another member")
}

func TestReportLeave_AdminMayRequestForAnotherMember(t *testing.T) {
	// Arrange
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	bobID, err := server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")

	// Act
	input := &ReportLeaveInput{}
	input.Body.MemberID = bobID
	input.Body.StartDate = start
	input.Body.EndDate = start
	resp, err := server.handleReportLeave(ctx, input)

	// Assert
	require.NoError(t, err)
	assert.NotEmpty(t, resp.Body.ProposalID)

	proposals, err := server.db.ListLeaveProposalsByStatus(ctx, database.LeaveProposalStatusProposed)
	require.NoError(t, err)
	require.Len(t, proposals, 1)
	assert.Equal(t, bobID, proposals[0].MemberID,
		"an admin may file a request on another member's behalf")
}
