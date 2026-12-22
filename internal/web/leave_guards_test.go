package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHandleLeaveEdit_RefusesAnUnboundedLeave pins the length bound on
// a leave.
//
// The engine assigns a cover for every business day of an absence, so
// a leave that runs until 2099 is 73,000 covers: the edit path has to
// refuse a range it cannot honor, the way the schedule generator
// does.
//
// A member who tries it is refused for moving their leave at all
// (403); an admin, who may move any leave, is refused by the length
// rule itself (400).
func TestHandleLeaveEdit_RefusesAnUnboundedLeave(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 0, 10).Format("2006-01-02")
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, start, start, database.LeaveTypeLeave)
	require.NoError(t, err)

	body := "member_id=" + aliceID + "&start_date=" + start + "&end_date=2099-12-31"
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/"+leaveID+"/edit", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", false)
	req = withChiParam(req, leaveID)

	rr := httptest.NewRecorder()
	h.handleLeaveEdit(rr, req)

	assert.Equal(t, http.StatusForbidden, rr.Code, "an unbounded leave is refused")

	// The row on disk is unchanged.
	rows, err := db.GetLeaveRecords(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, start, rows[0].StartDate.Format("2006-01-02"))
}

// The length bound holds for the admin too: an admin may move a
// leave, but not one the cover engine cannot honor.
func TestHandleLeaveEdit_AdminMayNotWriteAnUnboundedLeave(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 0, 10).Format("2006-01-02")
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, start, start, database.LeaveTypeLeave)
	require.NoError(t, err)

	body := "member_id=" + aliceID + "&start_date=" + start + "&end_date=2099-12-31"
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/"+leaveID+"/edit", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "admin@example.com", "Admin", true)
	req = withChiParam(req, leaveID)

	rr := httptest.NewRecorder()
	h.handleLeaveEdit(rr, req)

	assert.Equal(t, http.StatusBadRequest, rr.Code, "an unbounded leave is refused")

	// The row on disk is unchanged.
	rows, err := db.GetLeaveRecords(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, start, rows[0].StartDate.Format("2006-01-02"))
}

// TestHandleLeaveEdit_MissingLeaveIsNotFound pins the status of a
// leave row that is not there: a 404, not a server fault.
func TestHandleLeaveEdit_MissingLeaveIsNotFound(t *testing.T) {
	ctx := context.Background()
	_, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	body := "member_id=&start_date=2026-01-01&end_date=2026-01-02"
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/no-such-leave/edit", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", false)
	req = withChiParam(req, "no-such-leave")

	rr := httptest.NewRecorder()
	h.handleLeaveEdit(rr, req)

	assert.Equal(t, http.StatusNotFound, rr.Code)
}

// TestHandleLeaveDelete_MissingLeaveIsNotFound pins the same for the
// delete path.
func TestHandleLeaveDelete_MissingLeaveIsNotFound(t *testing.T) {
	ctx := context.Background()
	_, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/no-such-leave/delete", strings.NewReader(""))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", false)
	req = withChiParam(req, "no-such-leave")

	rr := httptest.NewRecorder()
	h.handleLeaveDelete(rr, req)

	assert.Equal(t, http.StatusNotFound, rr.Code)
}

// TestHandleLeaveProposalCreate_RefusesAnUnboundedLeave pins the
// bound on the request path: the end date is what the engine walks,
// so a request for leave until 2099 is refused too.
func TestHandleLeaveProposalCreate_RefusesAnUnboundedLeave(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().Format("2006-01-02")
	body := "member_id=" + aliceID + "&start_date=" + start + "&end_date=2099-12-31&leave_type=leave"
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/report", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", false)

	rr := httptest.NewRecorder()
	h.handleLeaveProposalCreate(rr, req)

	assert.NotEqual(t, http.StatusInternalServerError, rr.Code)
	assert.NotEqual(t, http.StatusCreated, rr.Code)

	proposals, err := db.ListLeaveProposals(ctx)
	require.NoError(t, err)
	assert.Empty(t, proposals, "the request was not filed")
}
