package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/rota"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The edit runs as an admin: a member may not MOVE their own leave
// (the approval queue would be walked around), so the rule this test
// pins is the admin's path.
// // TestHandleLeaveEdit_MovesTheCoversWithTheLeave pins the covers of
// a leave whose dates moved. The member is no longer away on the day
// the leave used to cover, so the cover on that day is stale and must
// go — otherwise the rota shows somebody covering a colleague who is
// at their desk.
func TestHandleLeaveEdit_MovesTheCoversWithTheLeave(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)

	// A schedule first: a cover can only be assigned for a day that
	// already has somebody on duty.
	engine := rota.NewEngine(db)
	start := testutil.NextBusinessDay(time.Now().UTC())
	require.NoError(t, engine.GenerateSchedule(ctx, start, start.AddDate(0, 0, 6)))

	rows, err := db.GetAssignmentsByDateRange(ctx,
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
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, oldDay, oldDay, database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, engine.AssignCoversForActiveLeaves(ctx))
	require.NotEmpty(t, coverMembers(t, db, oldDay), "the leave day must have a cover before the edit")

	body := "member_id=" + aliceID + "&start_date=" + newDay + "&end_date=" + newDay + "&leave_type=leave"
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/"+leaveID+"/edit", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", true)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", leaveID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))

	rr := httptest.NewRecorder()
	h.handleLeaveEdit(rr, req)
	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())

	assert.Empty(t, coverMembers(t, db, oldDay),
		"the cover on the old day must be removed — Alice is not away that day any more")
	assert.NotEmpty(t, coverMembers(t, db, newDay), "the new day must have a cover")
}

// TestHandleLeaveEdit_MissingSessionIs401 pins the missing-session
// contract: a handler that mutates per-user data must refuse with
// 401 when the session is missing from the context, never dereference
// a nil user.
func TestHandleLeaveEdit_MissingSessionIs401(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, "2026-09-01", "2026-09-02", database.LeaveTypeLeave)
	require.NoError(t, err)

	body := "member_id=" + aliceID + "&start_date=2026-09-03&end_date=2026-09-04"
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/"+leaveID+"/edit", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", leaveID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))

	rr := httptest.NewRecorder()
	h.handleLeaveEdit(rr, req)

	assert.Equal(t, http.StatusUnauthorized, rr.Code,
		"a missing session must be refused with 401, body=%s", rr.Body.String())
	unchanged, err := db.GetLeaveByID(ctx, leaveID)
	require.NoError(t, err)
	assert.Equal(t, "2026-09-01", unchanged.StartDate.Format("2006-01-02"),
		"the leave must be untouched")
}

// TestHandleLeaveDelete_MissingSessionIs401 is the delete half of the
// same contract.
func TestHandleLeaveDelete_MissingSessionIs401(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, "2026-09-01", "2026-09-02", database.LeaveTypeLeave)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/leave/"+leaveID+"/delete", nil)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", leaveID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))

	rr := httptest.NewRecorder()
	h.handleLeaveDelete(rr, req)

	assert.Equal(t, http.StatusUnauthorized, rr.Code,
		"a missing session must be refused with 401, body=%s", rr.Body.String())
	rows, err := db.GetLeaveRecords(ctx)
	require.NoError(t, err)
	assert.Len(t, rows, 1, "the leave must still be there")
}

// coverMembers returns the members covering the given date.
func coverMembers(t *testing.T, db *database.DB, date string) []string {
	t.Helper()
	rows, err := db.GetAssignmentsByDate(t.Context(), date)
	require.NoError(t, err)
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.IsCover {
			out = append(out, row.MemberID)
		}
	}
	return out
}
