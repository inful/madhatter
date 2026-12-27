package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/require"
)

// createTestProposal stores a pending proposal for the member.
func createTestProposal(t *testing.T, db *database.DB, memberID, startDate, endDate string) string {
	t.Helper()

	id, err := db.CreateLeaveProposal(context.Background(), database.LeaveProposal{
		MemberID:  memberID,
		StartDate: startDate,
		EndDate:   endDate,
	})
	require.NoError(t, err)
	return id
}

// approveProposal posts the approve action for a proposal as the given
// user.
func approveProposal(h *Handler, id, email, name string, isAdmin bool) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/leave/proposals/"+id+"/approve", nil)
	req = withChiParam(req, id)
	req = withUser(req, email, name, isAdmin)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalApprove(rr, req)
	return rr
}

// coverRotationIndex reads the cover rotation state, treating "no state
// yet" as index zero.
func coverRotationIndex(t *testing.T, db *database.DB) int {
	t.Helper()

	_, index, _, err := db.GetCoverRotationState(context.Background())
	if err != nil {
		return 0
	}
	return index
}

func TestApproveLeaveProposal_CreatesLeaveAndMarksApproved(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	end := time.Now().UTC().AddDate(0, 1, 2).Format("2006-01-02")
	proposalID := createTestProposal(t, db, aliceID, start, end)

	// Act
	rr := approveProposal(h, proposalID, "admin@example.com", "Admin", true)

	// Assert
	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())

	leaves, err := db.GetLeaveRecords(ctx)
	require.NoError(t, err)
	require.Len(t, leaves, 1, "approving creates the leave")
	require.Equal(t, aliceID, leaves[0].MemberID)
	require.Equal(t, start, leaves[0].StartDate.Format("2006-01-02"))
	require.Equal(t, end, leaves[0].EndDate.Format("2006-01-02"))

	proposal, err := db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	require.Equal(t, database.LeaveProposalStatusApproved, proposal.Status)
}

func TestApproveLeaveProposal_AssignsCoverForNearDates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Arrange — leave starting tomorrow, with the schedule in place.
		ctx := context.Background()
		db, h, cleanup := setupGuidanceHandler(t)
		t.Cleanup(cleanup)

		// A Monday, so tomorrow is a working day: the schedule has
		// nobody on a weekend, and the test no longer depends on the
		// day it happens to run on.
		testutil.PinClock(t, time.Date(2026, 3, 2, 9, 0, 0, 0, time.Local))
		const tomorrow = "2026-03-03"

		_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
		require.NoError(t, err)
		bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
		require.NoError(t, err)

		_, err = h.maintenance.EnsureSchedule(ctx)
		require.NoError(t, err)

		// The member rostered for that day is the one who needs a cover.
		assignments, err := db.GetAssignmentsByDate(ctx, tomorrow)
		require.NoError(t, err)
		require.NotEmpty(t, assignments, "the schedule should cover tomorrow")
		onDuty := assignments[0].MemberID

		proposalID := createTestProposal(t, db, onDuty, tomorrow, tomorrow)

		// Act
		rr := approveProposal(h, proposalID, "admin@example.com", "Admin", true)
		require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())

		// Assert — the on-call day gets a cover.
		after, err := db.GetAssignmentsByDate(ctx, tomorrow)
		require.NoError(t, err)
		hasCover := false
		for _, a := range after {
			if a.IsCover {
				hasCover = true
				require.NotEqual(t, onDuty, a.MemberID, "the person on leave cannot cover themselves")
			}
		}
		require.True(t, hasCover, "a cover assignment should exist for %s", tomorrow)
		_ = bobID
	})
}

func TestApproveLeaveProposal_FarFutureLeaveCreatesNoCoverRows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// A Monday, so the six-months-out dates below are weekdays:
		// the test no longer depends on the day it happens to run on.
		testutil.PinClock(t, time.Date(2026, 3, 2, 9, 0, 0, 0, time.Local))

		// Arrange — leave six months out: no rota exists that far ahead,
		// so no cover can be assigned yet.
		ctx := context.Background()
		db, h, cleanup := setupGuidanceHandler(t)
		t.Cleanup(cleanup)

		aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
		require.NoError(t, err)

		_, err = h.maintenance.EnsureSchedule(ctx)
		require.NoError(t, err)

		farStart := time.Now().UTC().AddDate(0, 6, 0).Format("2006-01-02")
		farEnd := time.Now().UTC().AddDate(0, 6, 2).Format("2006-01-02")
		proposalID := createTestProposal(t, db, aliceID, farStart, farEnd)

		beforeIndex := coverRotationIndex(t, db)

		// Act
		rr := approveProposal(h, proposalID, "admin@example.com", "Admin", true)
		require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())

		// Assert — nothing was written for those dates and the cover
		// rotation did not move.
		assignments, err := db.GetAssignmentsByDate(ctx, farStart)
		require.NoError(t, err)
		require.Empty(t, assignments, "no rota rows exist for a date that far ahead")

		require.Equal(t, beforeIndex, coverRotationIndex(t, db), "the cover rotation must not move for a far-future leave")
	})
}

func TestApproveLeaveProposal_NonAdminIs403(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	proposalID := createTestProposal(t, db, aliceID, start, start)

	// Act — a regular member tries to approve.
	rr := approveProposal(h, proposalID, "alice@example.com", "Alice", false)

	// Assert
	require.Equal(t, http.StatusForbidden, rr.Code)

	proposal, err := db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	require.Equal(t, database.LeaveProposalStatusProposed, proposal.Status,
		"the proposal must not be decided by a non-admin")

	leaves, err := db.GetLeaveRecords(ctx)
	require.NoError(t, err)
	require.Empty(t, leaves, "no leave may be created by a non-admin")
}

func TestApproveLeaveProposal_MissingSessionIs401(t *testing.T) {
	// Arrange — a raw POST with no session at all.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	proposalID := createTestProposal(t, db, aliceID, start, start)

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/proposals/"+proposalID+"/approve", nil)
	req = withChiParam(req, proposalID)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalApprove(rr, req)

	// Assert
	require.Equal(t, http.StatusUnauthorized, rr.Code)

	proposal, err := db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	require.Equal(t, database.LeaveProposalStatusProposed, proposal.Status)
}

func TestApproveLeaveProposal_AlreadyDecidedIs409(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	end := time.Now().UTC().AddDate(0, 1, 2).Format("2006-01-02")
	proposalID := createTestProposal(t, db, aliceID, start, end)

	require.Equal(t, http.StatusSeeOther, approveProposal(h, proposalID, "admin@example.com", "Admin", true).Code)

	// Act — the same proposal approved a second time.
	rr := approveProposal(h, proposalID, "admin@example.com", "Admin", true)

	// Assert
	require.Equal(t, http.StatusConflict, rr.Code)

	leaves, err := db.GetLeaveRecords(ctx)
	require.NoError(t, err)
	require.Len(t, leaves, 1, "the second approval must not create a second leave")
}

func TestApproveLeaveProposal_OverlappingLeaveIs409(t *testing.T) {
	// Arrange — the member already has leave over the range.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	end := time.Now().UTC().AddDate(0, 1, 2).Format("2006-01-02")
	_, err = db.CreateLeaveRecord(ctx, aliceID, start, end, database.LeaveTypeLeave)
	require.NoError(t, err)

	proposalID := createTestProposal(t, db, aliceID, start, end)

	// Act
	rr := approveProposal(h, proposalID, "admin@example.com", "Admin", true)

	// Assert
	require.Equal(t, http.StatusConflict, rr.Code)

	leaves, err := db.GetLeaveRecords(ctx)
	require.NoError(t, err)
	require.Len(t, leaves, 1, "no second leave may be created")

	proposal, err := db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	require.Equal(t, database.LeaveProposalStatusProposed, proposal.Status)
}

func TestApproveLeaveProposal_WithdrawsConflictingWFH(t *testing.T) {
	// Arrange — Bob has WFH approved for the day Alice takes leave.
	// The approval must free that WFH day so the team keeps its
	// on-site floor.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	day := testutil.NextBusinessDay(time.Now().UTC()).Format("2006-01-02")
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, bobID, day, time.Now().UTC()))

	proposalID := createTestProposal(t, db, aliceID, day, day)

	// Act
	rr := approveProposal(h, proposalID, "admin@example.com", "Admin", true)
	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())

	// Assert — Bob's WFH day was withdrawn.
	rows, err := db.GetWFHRequestsByMember(ctx, bobID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, database.WFHStatusWithdrawn, rows[0].Status,
		"the conflicting WFH day must be withdrawn so the floor holds")
}

// TestDenyLeaveProposal_RefusesAnOverlongReason pins the length
// bound on a denial reason.
//
// The reason goes into the database and into the email the proposer
// reads: a megabyte of text in an email is not a reason, it is a way
// to fill the outbox.
func TestDenyLeaveProposal_RefusesAnOverlongReason(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	proposalID := createTestProposal(t, db, aliceID, start, start)

	form := url.Values{}
	form.Set("denial_reason", strings.Repeat("x", maxDenialReasonLength+1))
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/proposals/"+proposalID+"/deny", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withChiParam(req, proposalID)
	req = withUser(req, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalDeny(rr, req)

	require.Equal(t, http.StatusBadRequest, rr.Code, "body=%s", rr.Body.String())

	// The request is still waiting for a decision.
	proposal, err := db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	require.Equal(t, database.LeaveProposalStatusProposed, proposal.Status)
	require.Empty(t, proposal.DenialReason)
}

func TestDenyLeaveProposal_StoresReason(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	proposalID := createTestProposal(t, db, aliceID, start, start)

	// Act
	form := url.Values{}
	form.Set("denial_reason", "We need cover that week")
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/proposals/"+proposalID+"/deny", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withChiParam(req, proposalID)
	req = withUser(req, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalDeny(rr, req)

	// Assert
	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())

	proposal, err := db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	require.Equal(t, database.LeaveProposalStatusDenied, proposal.Status)
	require.Equal(t, "We need cover that week", proposal.DenialReason)

	leaves, err := db.GetLeaveRecords(ctx)
	require.NoError(t, err)
	require.Empty(t, leaves, "a denied proposal creates no leave")
}

func TestCancelLeaveProposal_NonOwnerIs403(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	proposalID := createTestProposal(t, db, aliceID, start, start)

	// Act — Bob tries to cancel Alice's request.
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/proposals/"+proposalID+"/cancel", nil)
	req = withChiParam(req, proposalID)
	req = withUser(req, "bob@example.com", "Bob", false)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalCancel(rr, req)

	// Assert
	require.Equal(t, http.StatusForbidden, rr.Code)

	proposal, err := db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	require.Equal(t, database.LeaveProposalStatusProposed, proposal.Status,
		"another member must not cancel the request")
}

func TestCancelLeaveProposal_OwnerSucceeds(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	proposalID := createTestProposal(t, db, aliceID, start, start)

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/proposals/"+proposalID+"/cancel", nil)
	req = withChiParam(req, proposalID)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalCancel(rr, req)

	// Assert
	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())

	proposal, err := db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	require.Equal(t, database.LeaveProposalStatusCancelled, proposal.Status)
}

func TestLeaveManagementPage_ListsOwnProposals(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	aliceProposal := createTestProposal(t, db, aliceID, start, start)
	createTestProposal(t, db, bobID, start, start)

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/manage", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveManagement(rr, req)

	// Assert
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	require.Contains(t, body, start, "the caller's own request should be listed")
	require.NotContains(t, body, bobID, "another member's request must not be listed")
	_ = aliceProposal
}

func TestLeaveManagementPage_MissingSessionIs401(t *testing.T) {
	// Arrange — a raw request with no session at all.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/manage", nil)
	rr := httptest.NewRecorder()
	h.handleLeaveManagement(rr, req)

	// Assert
	require.Equal(t, http.StatusUnauthorized, rr.Code)
}

func TestDenyLeaveProposal_MissingSessionIs401(t *testing.T) {
	// Arrange — a raw POST with no session at all.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	proposalID := createTestProposal(t, db, aliceID, start, start)

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/proposals/"+proposalID+"/deny", nil)
	req = withChiParam(req, proposalID)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalDeny(rr, req)

	// Assert
	require.Equal(t, http.StatusUnauthorized, rr.Code)

	proposal, err := db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	require.Equal(t, database.LeaveProposalStatusProposed, proposal.Status,
		"a request may not be decided without a session")
}

func TestDenyLeaveProposal_NonAdminIs403(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	proposalID := createTestProposal(t, db, aliceID, start, start)

	// Act — a regular member tries to decline somebody's request.
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/proposals/"+proposalID+"/deny", nil)
	req = withChiParam(req, proposalID)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalDeny(rr, req)

	// Assert
	require.Equal(t, http.StatusForbidden, rr.Code)

	proposal, err := db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	require.Equal(t, database.LeaveProposalStatusProposed, proposal.Status,
		"a non-admin may not decide a request")
}

func TestCancelLeaveProposal_MissingSessionIs401(t *testing.T) {
	// Arrange — a raw POST with no session at all.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	proposalID := createTestProposal(t, db, aliceID, start, start)

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/leave/proposals/"+proposalID+"/cancel", nil)
	req = withChiParam(req, proposalID)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalCancel(rr, req)

	// Assert
	require.Equal(t, http.StatusUnauthorized, rr.Code)

	proposal, err := db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	require.Equal(t, database.LeaveProposalStatusProposed, proposal.Status,
		"a request may not be withdrawn without a session")
}

func TestWriteProposalError_DatabaseBusyIsAConflict(t *testing.T) {
	// Arrange — SQLite could not take the write lock, which happens
	// when two admins decide the same request at once.
	_, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	rr := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/leave/proposals/x/approve", nil)

	// Act
	h.writeProposalError(rr, req, database.ErrDatabaseBusy)

	// Assert — a conflict, not a server error.
	require.Equal(t, http.StatusConflict, rr.Code)
}

func TestLeaveProposalQueue_ShowsTheWithdrawalOutcome(t *testing.T) {
	// Arrange — an admin withdrew a request and landed back on the
	// queue.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	createTestProposal(t, db, aliceID, start, start)

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodGet,
		signedFlashURL(t, "/admin/leave/queue", Flash{
			Kind:      FlashKindLeaveProposalCancelled,
			Status:    "ok",
			StartDate: start,
			EndDate:   start,
		}), nil)
	req = withUser(req, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalQueue(rr, req)

	// Assert
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	require.Contains(t, rr.Body.String(), "withdrawn",
		"the queue must say the request was withdrawn")
}

func TestLeaveProposalQueue_SaysABackdatedRequestAlreadyStarted(t *testing.T) {
	// Arrange — a request for days that have already passed.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	past := time.Now().UTC().AddDate(0, 0, -3).Format("2006-01-02")
	createTestProposal(t, db, aliceID, past, past)

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin/leave/queue", nil)
	req = withUser(req, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalQueue(rr, req)

	// Assert — not "in -3 days".
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	require.Contains(t, body, "already started")
	require.NotContains(t, body, "in -3 days")
}
