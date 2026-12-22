package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The edit runs as an admin: a member may not MOVE their own leave
// (the approval queue would be walked around), so the overlap rule
// this test pins is the admin's path.
// // TestHandleLeaveEdit_RefusesAnOverlap pins that the edit path
// checks for an overlap, like the proposal path and the API's report
// path do.
//
// A member with leave on the 10th edits it onto the 12th, where
// another leave already sits: two overlapping rows for one person.
// The dashboard merges them and the calendar emits two events for the
// same days.
func TestHandleLeaveEdit_RefusesAnOverlap(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// The dates are anchored to today: a member may not edit their
	// leave into the past, so a hardcoded date would stop being a
	// valid edit as the calendar moves.
	day := time.Now().UTC().AddDate(0, 0, 10).Format("2006-01-02")
	clash := time.Now().UTC().AddDate(0, 0, 12).Format("2006-01-02")

	// The leave that is being edited.
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)

	// Another leave that the edit would land on.
	_, err = db.CreateLeaveRecord(ctx, aliceID, clash, clash, database.LeaveTypeLeave)
	require.NoError(t, err)

	form := url.Values{}
	form.Set("member_id", aliceID)
	form.Set("start_date", clash)
	form.Set("end_date", clash)
	form.Set("leave_type", database.LeaveTypeLeave)

	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/leave/"+leaveID+"/edit",
		strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", true)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", leaveID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))

	rr := httptest.NewRecorder()
	h.handleLeaveEdit(rr, req)

	assert.Equal(t, http.StatusConflict, rr.Code,
		"an overlapping edit must be refused, body=%s", rr.Body.String())

	// The row on disk must be unchanged.
	rec, err := db.GetLeaveByID(ctx, leaveID)
	require.NoError(t, err)
	assert.Equal(t, day, rec.StartDate.Format("2006-01-02"),
		"the refused edit must not have moved the leave")
}

// TestHandleLeaveEdit_AllowsEditingItsOwnDates pins that the
// overlap check excludes the row being edited: moving a leave to its
// own dates is not an overlap with itself.
func TestHandleLeaveEdit_AllowsEditingItsOwnDates(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	day := time.Now().UTC().AddDate(0, 0, 10).Format("2006-01-02")
	last := time.Now().UTC().AddDate(0, 0, 12).Format("2006-01-02")

	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, day, last, database.LeaveTypeLeave)
	require.NoError(t, err)

	form := url.Values{}
	form.Set("member_id", aliceID)
	form.Set("start_date", day)
	form.Set("end_date", last)
	form.Set("leave_type", database.LeaveTypeLeave)

	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/leave/"+leaveID+"/edit",
		strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", false)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", leaveID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))

	rr := httptest.NewRecorder()
	h.handleLeaveEdit(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())

	rec, err := db.GetLeaveByID(ctx, leaveID)
	require.NoError(t, err)
	assert.Equal(t, day, rec.StartDate.Format("2006-01-02"))
	assert.Equal(t, last, rec.EndDate.Format("2006-01-02"))
}

// The edit runs as an admin: a member may not MOVE their own leave
// (the approval queue would be walked around).
// // TestHandleLeaveEdit_AllowsAnAdjacentRange pins that abutting
// ranges do not overlap: a leave ending the day before the new one
// starts is not an overlap.
func TestHandleLeaveEdit_AllowsAnAdjacentRange(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	day := time.Now().UTC().AddDate(0, 0, 10).Format("2006-01-02")
	last := time.Now().UTC().AddDate(0, 0, 12).Format("2006-01-02")
	next := time.Now().UTC().AddDate(0, 0, 13).Format("2006-01-02")
	after := time.Now().UTC().AddDate(0, 0, 15).Format("2006-01-02")

	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, day, last, database.LeaveTypeLeave)
	require.NoError(t, err)

	form := url.Values{}
	form.Set("member_id", aliceID)
	form.Set("start_date", next)
	form.Set("end_date", after)
	form.Set("leave_type", database.LeaveTypeLeave)

	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/leave/"+leaveID+"/edit",
		strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", true)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", leaveID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))

	rr := httptest.NewRecorder()
	h.handleLeaveEdit(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())
}
