package database

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestGetLeaveByDate_KeepsFiledBy pins that the day reader names who
// filed the leave.
//
// The leave was filed by somebody else: a sick-leave filed on behalf
// of a colleague, say. The reader that built the record by hand
// copied source_proposal_id but not filed_by, so the record came back
// with an empty filer — the same absence read from this query named
// one filer, and the same absence read from the other three queries
// named another.
func TestGetLeaveByDate_KeepsFiledBy(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 0, 7)
	startDate := start.Format("2006-01-02")
	endDate := start.AddDate(0, 0, 2).Format("2006-01-02")

	_, err = db.CreateLeaveRecord(ctx, memberID, startDate, endDate, LeaveTypeLeave, "filer-user-1")
	require.NoError(t, err)

	leaves, err := db.GetLeaveByDate(ctx, startDate)
	require.NoError(t, err)
	require.Len(t, leaves, 1)
	require.Equal(t, "filer-user-1", leaves[0].FiledBy,
		"the day reader must name who filed the leave")
}
