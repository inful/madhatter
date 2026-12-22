package api

import (
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUpdateLeave_RefusesARangeOutsideTheRules pins that the API
// applies the same range rules as the web form.
//
// The update path validated nothing: a leave of a hundred years was
// accepted, and the engine walks every day of it on every leave
// change — one bad row made every later leave operation about 700 ms
// slower, and a thousand years made it seven seconds. The web form
// has refused that range since the rules were written.
func TestUpdateLeave_RefusesARangeOutsideTheRules(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	day := time.Now().UTC().AddDate(0, 0, 10).Format("2006-01-02")
	leaveID, err := server.db.CreateLeaveRecord(ctx, aliceID, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)

	input := &UpdateLeaveInput{ID: leaveID}
	input.Body.MemberID = aliceID
	input.Body.StartDate = day
	input.Body.EndDate = day
	input.Body.LeaveType = database.LeaveTypeLeave

	t.Run("a reversed range is the caller's mistake", func(t *testing.T) {
		input.Body.StartDate = day
		input.Body.EndDate = time.Now().UTC().AddDate(0, 0, 5).Format("2006-01-02")

		_, err := server.handleUpdateLeave(ctx, input)
		require.Error(t, err, "a reversed range must be refused")
		assert.Equal(t, 400, err.(interface{ GetStatus() int }).GetStatus(),
			"a reversed range is the caller's mistake, not a server fault")
	})

	t.Run("a hundred-year leave is refused", func(t *testing.T) {
		input.Body.StartDate = day
		input.Body.EndDate = time.Now().UTC().AddDate(100, 0, 0).Format("2006-01-02")

		_, err := server.handleUpdateLeave(ctx, input)
		require.Error(t, err, "a hundred-year leave must be refused")
		assert.Equal(t, 400, err.(interface{ GetStatus() int }).GetStatus())
	})

	t.Run("the row on disk is unchanged", func(t *testing.T) {
		post, err := server.db.GetLeaveByID(ctx, leaveID)
		require.NoError(t, err)
		require.NotNil(t, post)
		assert.Equal(t, day, post.StartDate.Format("2006-01-02"))
		assert.Equal(t, day, post.EndDate.Format("2006-01-02"))
	})
}

// TestReportLeave_RefusesAnUnboundedRange pins the same rule on the
// request path: the proposal carried no length bound, so a request
// for a century of leave was accepted and the approval would have
// assigned a cover for every working day of it.
func TestReportLeave_RefusesAnUnboundedRange(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	input := &ReportLeaveInput{}
	input.Body.MemberID = aliceID
	input.Body.StartDate = time.Now().UTC().AddDate(0, 0, 10).Format("2006-01-02")
	input.Body.EndDate = time.Now().UTC().AddDate(100, 0, 0).Format("2006-01-02")
	input.Body.LeaveType = database.LeaveTypeLeave

	_, err = server.handleReportLeave(ctx, input)
	require.Error(t, err, "a hundred-year request must be refused")
	assert.Equal(t, 400, err.(interface{ GetStatus() int }).GetStatus())

	proposals, err := server.db.ListLeaveProposalsByStatus(ctx, database.LeaveProposalStatusProposed)
	require.NoError(t, err)
	assert.Empty(t, proposals, "the refused request must not be written")
}
