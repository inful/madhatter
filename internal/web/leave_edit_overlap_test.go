package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHandleLeaveEdit_RefusesAnOverlap pins that the edit path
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

	// The leave that is being edited.
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, "2026-09-10", "2026-09-10", database.LeaveTypeLeave)
	require.NoError(t, err)

	// Another leave that the edit would land on.
	_, err = db.CreateLeaveRecord(ctx, aliceID, "2026-09-12", "2026-09-12", database.LeaveTypeLeave)
	require.NoError(t, err)

	form := url.Values{}
	form.Set("member_id", aliceID)
	form.Set("start_date", "2026-09-12")
	form.Set("end_date", "2026-09-12")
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

	assert.Equal(t, http.StatusConflict, rr.Code,
		"an overlapping edit must be refused, body=%s", rr.Body.String())

	// The row on disk must be unchanged.
	rec, err := db.GetLeaveByID(ctx, leaveID)
	require.NoError(t, err)
	assert.Equal(t, "2026-09-10", rec.StartDate.Format("2006-01-02"),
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

	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, "2026-09-10", "2026-09-12", database.LeaveTypeLeave)
	require.NoError(t, err)

	form := url.Values{}
	form.Set("member_id", aliceID)
	form.Set("start_date", "2026-09-10")
	form.Set("end_date", "2026-09-12")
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
	assert.Equal(t, "2026-09-10", rec.StartDate.Format("2006-01-02"))
	assert.Equal(t, "2026-09-12", rec.EndDate.Format("2006-01-02"))
}

// TestHandleLeaveEdit_AllowsAnAdjacentRange pins that abutting
// ranges do not overlap: a leave ending the day before the new one
// starts is not an overlap.
func TestHandleLeaveEdit_AllowsAnAdjacentRange(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, "2026-09-10", "2026-09-12", database.LeaveTypeLeave)
	require.NoError(t, err)

	form := url.Values{}
	form.Set("member_id", aliceID)
	form.Set("start_date", "2026-09-13")
	form.Set("end_date", "2026-09-15")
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
}
