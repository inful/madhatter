package database

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mustDate parses a YYYY-MM-DD date or fails the test.
func mustDate(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse("2006-01-02", value)
	require.NoError(t, err)
	return parsed
}

// TestDeleteOldDecidedLeaveProposals pins the request history's
// bound: the table used to keep every request for ever, while the
// absence a request produced was deleted 90 days after it ended.
//
// The rules the purge follows: a request still waiting for a decision
// is kept whatever its date, and a request whose leave is still on
// file is kept, because the leave row points at it.
func TestDeleteOldDecidedLeaveProposals(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	old := time.Now().UTC().AddDate(0, 0, -200).Format("2006-01-02")
	recent := time.Now().UTC().AddDate(0, 0, -10).Format("2006-01-02")
	// The cutoff is the retention horizon: a request older than this
	// is a candidate for the purge.
	cutoff := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -90)

	// An old, approved request whose leave is still on file.
	approvedID, err := db.CreateLeaveProposal(ctx, LeaveProposal{
		MemberID:  aliceID,
		StartDate: old,
		EndDate:   old,
		LeaveType: LeaveTypeLeave,
		Status:    LeaveProposalStatusApproved,
	})
	require.NoError(t, err)
	// The leave the approval created points back at the request.
	_, err = db.GetQueries().CreateLeaveRecord(ctx, sqlc.CreateLeaveRecordParams{
		ID:               "leave-for-" + approvedID,
		MemberID:         aliceID,
		StartDate:        mustDate(t, old),
		EndDate:          mustDate(t, old),
		LeaveType:        LeaveTypeLeave,
		SourceProposalID: sql.NullString{String: approvedID, Valid: true},
	})
	require.NoError(t, err)

	// An old, denied request: no leave, so nothing points at it.
	deniedID, err := db.CreateLeaveProposal(ctx, LeaveProposal{
		MemberID:  aliceID,
		StartDate: old,
		EndDate:   old,
		LeaveType: LeaveTypeLeave,
		Status:    LeaveProposalStatusDenied,
	})
	require.NoError(t, err)

	// An old request still waiting for a decision.
	pendingID, err := db.CreateLeaveProposal(ctx, LeaveProposal{
		MemberID:  aliceID,
		StartDate: old,
		EndDate:   old,
		LeaveType: LeaveTypeLeave,
		Status:    LeaveProposalStatusProposed,
	})
	require.NoError(t, err)

	// A recent, approved request.
	recentID, err := db.CreateLeaveProposal(ctx, LeaveProposal{
		MemberID:  aliceID,
		StartDate: recent,
		EndDate:   recent,
		LeaveType: LeaveTypeLeave,
		Status:    LeaveProposalStatusApproved,
	})
	require.NoError(t, err)

	require.NoError(t, db.DeleteOldDecidedLeaveProposals(ctx, cutoff))

	all, err := db.ListLeaveProposals(ctx)
	require.NoError(t, err)

	kept := make(map[string]bool)
	for _, p := range all {
		kept[p.ID] = true
	}
	assert.True(t, kept[approvedID], "a request whose leave is still on file is kept")
	assert.False(t, kept[deniedID], "an old denied request with no leave goes")
	assert.True(t, kept[pendingID], "a request waiting for a decision is kept")
	assert.True(t, kept[recentID], "a recent request is kept")
}
