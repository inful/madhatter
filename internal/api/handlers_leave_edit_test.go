package api

import (
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/rota"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUpdateLeave_MovesTheCoversWithTheLeave pins the covers of a
// leave whose dates moved through the API. The member is no longer
// away on the day the leave used to cover, so the cover on that day
// is stale and must go — the web edit path has the same rule.
func TestUpdateLeave_MovesTheCoversWithTheLeave(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = server.db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)

	// A schedule first: a cover can only be assigned for a day that
	// already has somebody on duty.
	engine := rota.NewEngine(server.db)
	start := testutil.NextBusinessDay(time.Now().UTC())
	require.NoError(t, engine.GenerateSchedule(ctx, start, start.AddDate(0, 0, 6)))

	rows, err := server.db.GetAssignmentsByDateRange(ctx,
		start.Format("2006-01-02"), start.AddDate(0, 0, 6).Format("2006-01-02"))
	require.NoError(t, err)
	aliceDays := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.MemberID == aliceID && !row.IsCover {
			aliceDays = append(aliceDays, row.Date)
		}
	}
	require.GreaterOrEqual(t, len(aliceDays), 2, "Alice must be on duty on at least two days")

	oldDay, newDay := aliceDays[0], aliceDays[1]
	leaveID, err := server.db.CreateLeaveRecord(ctx, aliceID, oldDay, oldDay, database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, engine.AssignCoversForActiveLeaves(ctx))
	require.NotEmpty(t, apiCoverMembers(t, server, oldDay), "the leave day must have a cover before the edit")

	input := &UpdateLeaveInput{ID: leaveID}
	input.Body.MemberID = aliceID
	input.Body.StartDate = newDay
	input.Body.EndDate = newDay
	input.Body.LeaveType = database.LeaveTypeLeave

	_, err = server.handleUpdateLeave(ctx, input)
	require.NoError(t, err)

	assert.Empty(t, apiCoverMembers(t, server, oldDay),
		"the cover on the old day must be removed — Alice is not away that day any more")
	assert.NotEmpty(t, apiCoverMembers(t, server, newDay), "the new day must have a cover")
}

// apiCoverMembers returns the members covering the given date.
func apiCoverMembers(t *testing.T, server *Server, date string) []string {
	t.Helper()
	rows, err := server.db.GetAssignmentsByDate(t.Context(), date)
	require.NoError(t, err)
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.IsCover {
			out = append(out, row.MemberID)
		}
	}
	return out
}
