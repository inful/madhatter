package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/require"
)

// proposalForm builds a form body for the proposal endpoint.
func proposalForm(memberID, startDate, endDate string) string {
	form := url.Values{}
	form.Set("member_id", memberID)
	form.Set("start_date", startDate)
	form.Set("end_date", endDate)
	form.Set("leave_type", database.LeaveTypeLeave)
	return form.Encode()
}

func TestLeaveProposalCreate_CreatesProposalNotLeave(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t, nil)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	end := time.Now().UTC().AddDate(0, 1, 2).Format("2006-01-02")

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/leave/report",
		strings.NewReader(proposalForm(aliceID, start, end)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalCreate(rr, req)

	// Assert — a proposal, not leave.
	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())

	proposals, err := db.ListLeaveProposalsByStatus(ctx, database.LeaveProposalStatusProposed)
	require.NoError(t, err)
	require.Len(t, proposals, 1)
	require.Equal(t, aliceID, proposals[0].MemberID)
	require.Equal(t, start, proposals[0].StartDate)
	require.Equal(t, end, proposals[0].EndDate)

	leaves, err := db.GetLeaveRecords(ctx)
	require.NoError(t, err)
	require.Empty(t, leaves, "a proposal must not create leave yet")
}

func TestLeaveProposalCreate_CoercesMemberIDToSelf(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t, nil)
	defer cleanup()

	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")

	// Act — a non-admin posts Bob's member id.
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/leave/report",
		strings.NewReader(proposalForm(bobID, start, start)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalCreate(rr, req)

	// Assert
	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())

	proposals, err := db.ListLeaveProposalsByStatus(ctx, database.LeaveProposalStatusProposed)
	require.NoError(t, err)
	require.Len(t, proposals, 1)
	require.NotEqual(t, bobID, proposals[0].MemberID, "a non-admin must not file a proposal for someone else")
	require.Equal(t, "alice@example.com", memberEmail(t, db, proposals[0].MemberID))
}

func TestLeaveProposalCreate_RejectsBackdatedStartForMember(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t, nil)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	past := time.Now().UTC().AddDate(0, 0, -3).Format("2006-01-02")

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/leave/report",
		strings.NewReader(proposalForm(aliceID, past, past)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalCreate(rr, req)

	// Assert
	require.Equal(t, http.StatusBadRequest, rr.Code)

	proposals, err := db.ListLeaveProposalsByStatus(ctx, database.LeaveProposalStatusProposed)
	require.NoError(t, err)
	require.Empty(t, proposals, "a backdated request must not be stored")
}

func TestLeaveProposalCreate_RejectsBeyondHorizon(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t, nil)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	atHorizon := time.Now().UTC().AddDate(0, 12, 0).Format("2006-01-02")
	beyondHorizon := time.Now().UTC().AddDate(0, 12, 1).Format("2006-01-02")

	// Act — the last day of the horizon is fine.
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/leave/report",
		strings.NewReader(proposalForm(aliceID, atHorizon, atHorizon)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalCreate(rr, req)
	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())

	// Act — one day beyond it is not.
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/leave/report",
		strings.NewReader(proposalForm(aliceID, beyondHorizon, beyondHorizon)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", false)
	rr = httptest.NewRecorder()
	h.handleLeaveProposalCreate(rr, req)

	// Assert
	require.Equal(t, http.StatusBadRequest, rr.Code)

	proposals, err := db.ListLeaveProposalsByStatus(ctx, database.LeaveProposalStatusProposed)
	require.NoError(t, err)
	require.Len(t, proposals, 1, "only the request inside the horizon is stored")
}

func TestLeaveProposalCreate_RejectsOverlapWithExistingLeave(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t, nil)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	end := time.Now().UTC().AddDate(0, 1, 2).Format("2006-01-02")
	_, err = db.CreateLeaveRecord(ctx, aliceID, start, end, database.LeaveTypeLeave)
	require.NoError(t, err)

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/leave/report",
		strings.NewReader(proposalForm(aliceID, start, end)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveProposalCreate(rr, req)

	// Assert
	require.Equal(t, http.StatusBadRequest, rr.Code)

	proposals, err := db.ListLeaveProposalsByStatus(ctx, database.LeaveProposalStatusProposed)
	require.NoError(t, err)
	require.Empty(t, proposals, "an overlapping request must not be stored")
}

func TestLeaveProposalCreate_MissingSessionIs401(t *testing.T) {
	// Arrange — a raw POST with no session at all.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t, nil)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/leave/report",
		strings.NewReader(proposalForm(aliceID, start, start)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.handleLeaveProposalCreate(rr, req)

	// Assert
	require.Equal(t, http.StatusUnauthorized, rr.Code)

	proposals, err := db.ListLeaveProposalsByStatus(ctx, database.LeaveProposalStatusProposed)
	require.NoError(t, err)
	require.Empty(t, proposals, "no proposal may be created without a session")
}

func TestLeaveImpactFragment(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t, nil)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	day := "2026-12-21"

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodGet,
		"/leave/impact?member_id="+aliceID+"&start_date="+day+"&end_date="+day, nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveImpact(rr, req)

	// Assert — the fragment carries the day's numbers and the floor.
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	require.Contains(t, body, day, "the day should be named")
	require.Contains(t, body, "Floor", "the floor should be shown")
	require.Contains(t, body, "On site", "the on-site count should be shown")
}

// memberEmail returns the email of the member with the given id.
func memberEmail(t *testing.T, db *database.DB, memberID string) string {
	t.Helper()

	member, err := db.GetMemberByID(context.Background(), memberID)
	require.NoError(t, err)
	return member.Email
}
