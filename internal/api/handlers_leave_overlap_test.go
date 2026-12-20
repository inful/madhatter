package api

import (
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUpdateLeave_RefusesAnOverlap pins that the API's update path
// refuses dates that clash with another leave of the same member.
//
// The web edit path and the report path both check; this one did
// not, so the API could put two overlapping rows on disk for one
// person.
func TestUpdateLeave_RefusesAnOverlap(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// The leave that is being moved.
	leaveID, err := server.db.CreateLeaveRecord(ctx, aliceID, "2026-09-10", "2026-09-10", database.LeaveTypeLeave)
	require.NoError(t, err)

	// Another leave that the move would land on.
	_, err = server.db.CreateLeaveRecord(ctx, aliceID, "2026-09-12", "2026-09-12", database.LeaveTypeLeave)
	require.NoError(t, err)

	input := &UpdateLeaveInput{ID: leaveID}
	input.Body.MemberID = aliceID
	input.Body.StartDate = "2026-09-12"
	input.Body.EndDate = "2026-09-12"
	input.Body.LeaveType = database.LeaveTypeLeave

	_, err = server.handleUpdateLeave(ctx, input)
	require.Error(t, err, "an overlapping update must be refused")

	var statusErr huma.StatusError
	require.ErrorAs(t, err, &statusErr)
	assert.Equal(t, http.StatusConflict, statusErr.GetStatus())

	// The row on disk must be unchanged.
	rec, err := server.db.GetLeaveByID(ctx, leaveID)
	require.NoError(t, err)
	assert.Equal(t, "2026-09-10", rec.StartDate.Format("2006-01-02"),
		"the refused update must not have moved the leave")
}

// TestUpdateLeave_AllowsMovingOntoItsOwnDates pins that the check
// excludes the row being updated: a leave always overlaps itself.
func TestUpdateLeave_AllowsMovingOntoItsOwnDates(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	leaveID, err := server.db.CreateLeaveRecord(ctx, aliceID, "2026-09-10", "2026-09-12", database.LeaveTypeLeave)
	require.NoError(t, err)

	input := &UpdateLeaveInput{ID: leaveID}
	input.Body.MemberID = aliceID
	input.Body.StartDate = "2026-09-10"
	input.Body.EndDate = "2026-09-12"
	input.Body.LeaveType = database.LeaveTypeLeave

	_, err = server.handleUpdateLeave(ctx, input)
	require.NoError(t, err)

	rec, err := server.db.GetLeaveByID(ctx, leaveID)
	require.NoError(t, err)
	assert.Equal(t, "2026-09-10", rec.StartDate.Format("2006-01-02"))
	assert.Equal(t, "2026-09-12", rec.EndDate.Format("2006-01-02"))
}
