package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The edit path answers to the same range rules as the request path.
//
// A member used to be able to edit their absence into a two-year-old
// range, or one past the planning horizon. The board is drawn over
// the horizon, so a range outside it is invisible -- the edit changed
// a row nobody could see, and the cover engine still walked it.
//
// The member's own rule fires first: a member who moves their leave
// at all gets the 403 that names the rule, whatever the range they
// moved it to. The row stays as it was either way.
func TestHandleLeaveEdit_RefusesARangeOutsideTheRules(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	day := time.Now().UTC().AddDate(0, 0, 10).Format("2006-01-02")
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)

	past := time.Now().UTC().AddDate(0, 0, -3).Format("2006-01-02")
	beyondHorizon := time.Now().UTC().AddDate(0, h.leavePlanningHorizonMonths()+1, 0).Format("2006-01-02")

	cases := []struct {
		name  string
		start string
		end   string
	}{
		{
			name:  "a range in the past",
			start: past,
			end:   past,
		},
		{
			name:  "a range past the planning horizon",
			start: beyondHorizon,
			end:   beyondHorizon,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			form := url.Values{}
			form.Set("member_id", aliceID)
			form.Set("start_date", tc.start)
			form.Set("end_date", tc.end)
			form.Set("leave_type", database.LeaveTypeLeave)

			req := httptest.NewRequestWithContext(ctx, http.MethodPost,
				"/leave/"+leaveID+"/edit", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req = withUser(req, "alice@example.com", "Alice", false)
			req = withChiParam(req, leaveID)

			rr := httptest.NewRecorder()
			h.handleLeaveEdit(rr, req)

			assert.Equal(t, http.StatusForbidden, rr.Code,
				"the edit must be refused, body=%s", rr.Body.String())

			// The row on disk is unchanged.
			rec, err := db.GetLeaveByID(ctx, leaveID)
			require.NoError(t, err)
			assert.Equal(t, day, rec.StartDate.Format("2006-01-02"),
				"the refused edit must not have moved the leave")
		})
	}
}

// The planning horizon applies to the admin too: an admin may record
// an absence that already happened, but not one the board does not
// reach.
func TestHandleLeaveEdit_AdminMayNotReachPastThePlanningHorizon(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	day := time.Now().UTC().AddDate(0, 0, 10).Format("2006-01-02")
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)

	beyondHorizon := time.Now().UTC().AddDate(0, h.leavePlanningHorizonMonths()+1, 0).Format("2006-01-02")
	form := url.Values{}
	form.Set("member_id", aliceID)
	form.Set("start_date", beyondHorizon)
	form.Set("end_date", beyondHorizon)
	form.Set("leave_type", database.LeaveTypeLeave)

	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/"+leaveID+"/edit", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "admin@example.com", "Admin", true)
	req = withChiParam(req, leaveID)

	rr := httptest.NewRecorder()
	h.handleLeaveEdit(rr, req)

	assert.Equal(t, http.StatusBadRequest, rr.Code,
		"the edit must be refused, body=%s", rr.Body.String())

	rec, err := db.GetLeaveByID(ctx, leaveID)
	require.NoError(t, err)
	assert.Equal(t, day, rec.StartDate.Format("2006-01-02"),
		"the refused edit must not have moved the leave")
}

// An admin may record an absence that already happened, so the
// backdate rule does not apply to them -- but the horizon still does.
func TestHandleLeaveEdit_AnAdminMayBackdate(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	day := time.Now().UTC().AddDate(0, 0, 10).Format("2006-01-02")
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)

	past := time.Now().UTC().AddDate(0, 0, -3).Format("2006-01-02")
	form := url.Values{}
	form.Set("member_id", aliceID)
	form.Set("start_date", past)
	form.Set("end_date", past)
	form.Set("leave_type", database.LeaveTypeLeave)

	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/"+leaveID+"/edit", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "admin@example.com", "Admin", true)
	req = withChiParam(req, leaveID)

	rr := httptest.NewRecorder()
	h.handleLeaveEdit(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())

	rec, err := db.GetLeaveByID(ctx, leaveID)
	require.NoError(t, err)
	assert.Equal(t, past, rec.StartDate.Format("2006-01-02"),
		"the admin's backdate must have been recorded")
}

// The rules are one helper, so the request path and the edit path
// cannot drift apart: the same range is accepted by one and refused
// by the other only if the helper is not shared.
func TestValidateLeaveRange_IsTheOneSetOfRules(t *testing.T) {
	t.Parallel()

	today := time.Now().UTC().Format("2006-01-02")
	past := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	future := time.Now().UTC().AddDate(0, 0, 10).Format("2006-01-02")

	// A member may not backdate, an admin may.
	require.ErrorIs(t, ValidateLeaveRange(past, past, false, 12), errLeaveProposalInPast)
	require.NoError(t, ValidateLeaveRange(past, past, true, 12))

	// An admin may correct a date, but not write a leave into the
	// distant past: approving one fills the rota for those days, and
	// the rota keeps a rolling window.
	longAgo := time.Now().UTC().AddDate(0, 0, -(database.LeaveRetentionDays + 10)).Format("2006-01-02")
	require.ErrorIs(t, ValidateLeaveRange(longAgo, longAgo, true, 12), errLeaveProposalTooFarBack)

	// Neither may reach past the horizon.
	beyond := time.Now().UTC().AddDate(0, 13, 0).Format("2006-01-02")
	require.ErrorIs(t, ValidateLeaveRange(beyond, beyond, false, 12), errLeaveProposalBeyondHorizon)
	require.ErrorIs(t, ValidateLeaveRange(beyond, beyond, true, 12), errLeaveProposalBeyondHorizon)

	// The dates must still be well formed and ordered.
	require.ErrorIs(t, ValidateLeaveRange("not-a-date", today, false, 12), errLeaveInvalidStartDate)
	require.ErrorIs(t, ValidateLeaveRange(today, "not-a-date", false, 12), errLeaveInvalidEndDate)
	assert.ErrorIs(t, ValidateLeaveRange(future, today, false, 12), errLeaveEndBeforeStart)
}

// The request path uses the same helper, so a member cannot file a
// request for a range the edit path would refuse.
func TestHandleLeaveProposalCreate_RefusesARangeOutsideTheRules(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	past := time.Now().UTC().AddDate(0, 0, -3).Format("2006-01-02")
	beyondHorizon := time.Now().UTC().AddDate(0, h.leavePlanningHorizonMonths()+1, 0).Format("2006-01-02")

	for _, tc := range []string{past, beyondHorizon} {
		form := url.Values{}
		form.Set("member_id", aliceID)
		form.Set("start_date", tc)
		form.Set("end_date", tc)
		form.Set("leave_type", database.LeaveTypeLeave)

		req := httptest.NewRequestWithContext(ctx, http.MethodPost,
			"/leave/report", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req = withUser(req, "alice@example.com", "Alice", false)

		rr := httptest.NewRecorder()
		h.handleLeaveProposalCreate(rr, req)

		assert.Equal(t, http.StatusBadRequest, rr.Code,
			"the request must be refused, body=%s", rr.Body.String())
	}

	proposals, err := db.ListLeaveProposals(ctx)
	require.NoError(t, err)
	assert.Empty(t, proposals, "neither request was filed")
}

// The reason on a refusal is the rule's own wording, not the
// database's: the reader needs to know which rule they hit.
func TestLeaveProposalMessage_KeepsTheRulesOwnWording(t *testing.T) {
	t.Parallel()

	assert.Equal(t, errLeaveProposalInPast.Error(),
		leaveProposalMessage(errLeaveProposalInPast))
	assert.Equal(t, errLeaveProposalBeyondHorizon.Error(),
		leaveProposalMessage(errLeaveProposalBeyondHorizon))

	// A failure on our side gets a fixed message, never the raw
	// error: "database is locked (5) (SQLITE_BUSY)" tells the reader
	// nothing.
	raw := errors.New("database is locked (5) (SQLITE_BUSY)")
	assert.NotContains(t, leaveProposalMessage(raw), "SQLITE")
	assert.NotEmpty(t, leaveProposalMessage(raw))
}

// A leave that has already started is still editable: the member may
// change its type. The dates stay as they are, so the range is not a
// backdate -- it is the range the row already has.
//
// The backdate rule used to run before the "a member may not move
// their own leave" rule, so every edit of a running leave was
// refused with a bare 400 and the member had no way to change
// anything at all.
func TestHandleLeaveEdit_MemberMayChangeTheTypeOfARunningLeave(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// The leave started yesterday and runs on.
	start := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	end := time.Now().UTC().AddDate(0, 0, 2).Format("2006-01-02")
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, start, end, database.LeaveTypeLeave)
	require.NoError(t, err)

	form := url.Values{}
	form.Set("member_id", aliceID)
	form.Set("start_date", start)
	form.Set("end_date", end)
	form.Set("leave_type", database.LeaveTypeConference)

	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/"+leaveID+"/edit", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", false)
	req = withChiParam(req, leaveID)

	rr := httptest.NewRecorder()
	h.handleLeaveEdit(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code,
		"the edit of a running leave must be accepted, body=%s", rr.Body.String())

	rec, err := db.GetLeaveByID(ctx, leaveID)
	require.NoError(t, err)
	assert.Equal(t, database.LeaveTypeConference, rec.LeaveType,
		"the new leave type must have been recorded")
	assert.Equal(t, start, rec.StartDate.Format("2006-01-02"),
		"the dates must not have moved")
}

// A member who tries to MOVE a running leave gets the explanatory
// 403, not the opaque 400 the backdate rule produced: the reader
// learns that the dates are the problem, not that the request was
// malformed.
func TestHandleLeaveEdit_MemberMovingARunningLeaveIsRefusedWith403(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	end := time.Now().UTC().AddDate(0, 0, 2).Format("2006-01-02")
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, start, end, database.LeaveTypeLeave)
	require.NoError(t, err)

	movedEnd := time.Now().UTC().AddDate(0, 0, 3).Format("2006-01-02")
	form := url.Values{}
	form.Set("member_id", aliceID)
	form.Set("start_date", start)
	form.Set("end_date", movedEnd)
	form.Set("leave_type", database.LeaveTypeLeave)

	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/"+leaveID+"/edit", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", false)
	req = withChiParam(req, leaveID)

	rr := httptest.NewRecorder()
	h.handleLeaveEdit(rr, req)

	assert.Equal(t, http.StatusForbidden, rr.Code,
		"a member who moves their own leave must get the 403, body=%s", rr.Body.String())
	assert.Contains(t, rr.Body.String(), "file a leave request instead",
		"the refusal must explain what to do instead")

	rec, err := db.GetLeaveByID(ctx, leaveID)
	require.NoError(t, err)
	assert.Equal(t, end, rec.EndDate.Format("2006-01-02"),
		"the refused move must not have changed the leave")
}

// An admin may move a leave that has already started -- an admin may
// record an absence that already happened.
func TestHandleLeaveEdit_AdminMayMoveARunningLeave(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	end := time.Now().UTC().AddDate(0, 0, 2).Format("2006-01-02")
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, start, end, database.LeaveTypeLeave)
	require.NoError(t, err)

	movedEnd := time.Now().UTC().AddDate(0, 0, 4).Format("2006-01-02")
	form := url.Values{}
	form.Set("member_id", aliceID)
	form.Set("start_date", start)
	form.Set("end_date", movedEnd)
	form.Set("leave_type", database.LeaveTypeLeave)

	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/"+leaveID+"/edit", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "admin@example.com", "Admin", true)
	req = withChiParam(req, leaveID)

	rr := httptest.NewRecorder()
	h.handleLeaveEdit(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code,
		"the admin's move must be accepted, body=%s", rr.Body.String())

	rec, err := db.GetLeaveByID(ctx, leaveID)
	require.NoError(t, err)
	assert.Equal(t, movedEnd, rec.EndDate.Format("2006-01-02"),
		"the admin's move must have been recorded")
}
