package api

import (
	"context"
	"database/sql"
	"net/http"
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

// TestReportLeave_RecordsTheFiler pins that a request filed through
// the API says who filed it.
//
// An admin can file a request on another member's behalf, so the row
// has to name the filer: on approval the request's created_by is
// copied into the absence's filed_by, and an API-filed absence used
// to record no filer at all.
func TestReportLeave_RecordsTheFiler(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	filerCtx := memberSessionContext(t, server, "filer@example.com", true)
	caller, ok := auth.GetUserFromContext(filerCtx)
	require.True(t, ok)
	require.NotEmpty(t, caller.UserID)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")

	input := &ReportLeaveInput{}
	input.Body.MemberID = aliceID
	input.Body.StartDate = start
	input.Body.EndDate = start
	_, err = server.handleReportLeave(filerCtx, input)
	require.NoError(t, err)

	proposals, err := server.db.ListLeaveProposalsByStatus(ctx, database.LeaveProposalStatusProposed)
	require.NoError(t, err)
	require.Len(t, proposals, 1)
	assert.Equal(t, caller.UserID, proposals[0].CreatedBy,
		"the request must record the id of the member who filed it")
}

// TestReportLeave_ForAMemberThatIsNotOnFileAnswers400 pins that a
// member that is not on file is a 400 — the caller's own mistake.
//
// The member lookup's error was swallowed into a 400 with nothing
// logged, so the 400 was the only answer the caller ever got.
func TestReportLeave_ForAMemberThatIsNotOnFileAnswers400(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")

	input := &ReportLeaveInput{}
	input.Body.MemberID = "00000000-0000-0000-0000-000000000000"
	input.Body.StartDate = start
	input.Body.EndDate = start

	_, err := server.handleReportLeave(ctx, input)
	require.Error(t, err)
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err),
		"a member that is not on file must be a 400")
}

// TestReportLeave_DatabaseFailureAnswers500 pins that a database
// failure is a 500, not a 400.
//
// The member lookup answered 400 for every error it got: a broken
// database was reported to the caller as an unknown team member, and
// nothing was logged. The shared resolver tells the two apart, and
// this copy has to as well.
func TestReportLeave_DatabaseFailureAnswers500(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")

	// The member table goes away: the overlap checks still work, the
	// member lookup cannot.
	_, err := server.db.ExecContext(ctx, "DROP TABLE team_members")
	require.NoError(t, err)

	input := &ReportLeaveInput{}
	input.Body.MemberID = "00000000-0000-0000-0000-000000000000"
	input.Body.StartDate = start
	input.Body.EndDate = start

	_, err = server.handleReportLeave(ctx, input)
	require.Error(t, err)
	assert.Equal(t, http.StatusInternalServerError, statusOf(t, err),
		"a database failure must be a 500")
}

// TestDeleteLeave_ForALeaveThatIsNotThereAnswers404 pins that a
// stale id is a 404, like the update path.
//
// The delete went straight to the maintenance service, which reported
// the missing row as a server fault: the client got a 500 and a
// tracker event for its own typo.
func TestDeleteLeave_ForALeaveThatIsNotThereAnswers404(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	_, err := server.handleDeleteLeave(ctx, &DeleteLeaveInput{ID: "00000000-0000-0000-0000-000000000000"})
	require.Error(t, err)
	assert.Equal(t, http.StatusNotFound, statusOf(t, err),
		"a leave that is not there must be a 404")
}

// TestUpdateLeave_ForALeaveThatIsNotThereAnswers404 pins that the
// update path answers the same way: the two verbs on one resource
// must not disagree about a stale id.
func TestUpdateLeave_ForALeaveThatIsNotThereAnswers404(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	memberID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	input := &UpdateLeaveInput{ID: "00000000-0000-0000-0000-000000000000"}
	input.Body.MemberID = memberID
	input.Body.StartDate = "2024-01-17"
	input.Body.EndDate = "2024-01-17"

	_, err = server.handleUpdateLeave(ctx, input)
	require.Error(t, err)
	assert.Equal(t, http.StatusNotFound, statusOf(t, err),
		"a leave that is not there must be a 404")
}

// TestUpdateLeave_ForAMemberThatIsNotOnFileAnswers400 pins that the
// update path answers a caller's typo the way the report path does.
//
// The report path answers 400 for a member that is not on file. The
// update path answered 500 and fired an error-tracker event for the
// same mistake, and the data layer turned every database failure
// into "member not found" on the way.
func TestUpdateLeave_ForAMemberThatIsNotOnFileAnswers400(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	memberID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	leaveID, err := server.db.CreateLeaveRecord(ctx, memberID,
		time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02"),
		time.Now().UTC().AddDate(0, 1, 2).Format("2006-01-02"),
		database.LeaveTypeLeave)
	require.NoError(t, err)

	input := &UpdateLeaveInput{ID: leaveID}
	input.Body.MemberID = "00000000-0000-0000-0000-000000000000"
	input.Body.StartDate = time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	input.Body.EndDate = time.Now().UTC().AddDate(0, 1, 2).Format("2006-01-02")

	_, err = server.handleUpdateLeave(ctx, input)
	require.Error(t, err)
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err),
		"a member that is not on file must be a 400, like the report path")
}
