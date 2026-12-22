package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupTestServer(t *testing.T) (*Server, func()) {
	t.Helper()

	// These tests issue direct HTTP requests without a cookie jar, so
	// they carry no CSRF token — the same reason the e2e harness turns
	// the protection off. The guard itself is exercised by
	// TestAPICSRF_CookieWriteNeedsAToken.
	t.Setenv("CSRF_ENABLED", "false")

	// Create temporary database
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")

	db, err := database.New(dbPath)
	require.NoError(t, err, "Failed to create test database")

	cleanup := func() {
		_ = db.Close()
	}

	// Create server with development = true to bypass authentication
	// This allows tests to focus on business logic without auth complexity
	server, err := NewServer(db, true)
	require.NoError(t, err, "Failed to create server")

	return server, cleanup
}

// createTestSession creates a test session for integration testing.
// This bypasses authentication for testing purposes.
func (s *Server) createTestSession(ctx context.Context) (string, error) {
	if s.sessionManager == nil {
		return "", errors.New("session manager not available")
	}

	// Create or get test user
	user, err := s.db.GetQueries().GetUserByEmail(ctx, "test@example.com")
	if err != nil {
		// User doesn't exist, create one
		user, err = s.db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
			Email:      "test@example.com",
			Name:       "Test User",
			Provider:   "fake",
			ProviderID: "test-user-id",
			IsAdmin:    sql.NullInt64{Int64: 1, Valid: true},
		})
		if err != nil {
			return "", err
		}
	}

	// Create session
	return s.sessionManager.CreateSession(ctx, user.ID)
}

// sessionTokenFor creates (or reuses) the user with the given email and
// returns a live session token for it. isAdmin decides the user's
// admin flag — the tests that need a non-admin caller pass false.
//
// The token is what a real client sends as the session_token cookie,
// so the tests that use it exercise the raw HTTP path.
func sessionTokenFor(t *testing.T, server *Server, email string, isAdmin bool) string {
	t.Helper()

	ctx := context.Background()
	user, err := server.db.GetQueries().GetUserByEmail(ctx, email)
	if err != nil {
		admin := sql.NullInt64{}
		if isAdmin {
			admin = sql.NullInt64{Int64: 1, Valid: true}
		}
		user, err = server.db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
			ID:         uuid.New().String(),
			Email:      email,
			Name:       email,
			Provider:   "fake",
			ProviderID: email,
			IsAdmin:    admin,
		})
		require.NoError(t, err)
	}

	token, err := server.sessionManager.CreateSession(ctx, user.ID)
	require.NoError(t, err)
	return token
}

// createTestContext creates a context with a test session for authenticated requests.
func createTestContext(t *testing.T, server *Server) context.Context {
	t.Helper()

	ctx := context.Background()
	sessionToken, err := server.createTestSession(ctx)
	require.NoError(t, err, "Failed to create test session")

	// Get the session data to add to context
	session, err := server.sessionManager.ValidateSession(ctx, sessionToken)
	require.NoError(t, err, "Failed to validate test session")

	// Add user session to context (this is what the handlers expect)
	return context.WithValue(ctx, auth.UserContextKey, session)
}

func TestTeamEndpoints(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	// Test adding team member
	t.Run("AddTeamMember", func(t *testing.T) {
		input := &AddTeamInput{}
		input.Body.Name = "Alice Johnson"
		input.Body.Email = "alice@example.com"

		resp, err := server.handleAddTeam(ctx, input)
		require.NoError(t, err)
		assert.NotEmpty(t, resp.Body.ID)
		assert.Equal(t, "Team member added successfully", resp.Body.Message)
	})

	// Test listing team members
	t.Run("ListTeamMembers", func(t *testing.T) {
		resp, err := server.handleListTeam(ctx, &struct{}{})
		require.NoError(t, err)
		assert.Len(t, resp.Body.Members, 1)
		assert.Equal(t, "Alice Johnson", resp.Body.Members[0].Name)
	})

	// Test updating team member
	t.Run("UpdateTeamMember", func(t *testing.T) {
		// Add a member first
		addInput := &AddTeamInput{}
		addInput.Body.Name = "Bob Smith"
		addInput.Body.Email = "bob@example.com"
		addResp, err := server.handleAddTeam(ctx, addInput)
		require.NoError(t, err)

		// Update the member
		updateInput := &UpdateTeamInput{
			ID: addResp.Body.ID,
		}
		updateInput.Body.Name = "Bob Johnson"
		updateInput.Body.Email = "bob.johnson@example.com"

		updateResp, err := server.handleUpdateTeam(ctx, updateInput)
		require.NoError(t, err)
		assert.Equal(t, "Team member updated successfully", updateResp.Body.Message)
	})

	// Test deleting team member
	t.Run("DeleteTeamMember", func(t *testing.T) {
		// Add a member first
		addInput := &AddTeamInput{}
		addInput.Body.Name = "Charlie Brown"
		addInput.Body.Email = "charlie@example.com"
		addResp, err := server.handleAddTeam(ctx, addInput)
		require.NoError(t, err)

		// Delete the member
		deleteInput := &DeleteTeamInput{
			ID: addResp.Body.ID,
		}

		deleteResp, err := server.handleDeleteTeam(ctx, deleteInput)
		require.NoError(t, err)
		assert.Equal(t, "Team member deleted successfully", deleteResp.Body.Message)
	})
}

func TestPresenceTodayEndpoint(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	// Create a few team members.
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = server.db.AddTeamMember(ctx, "Charlie", "charlie@example.com", nil)
	require.NoError(t, err)

	today := time.Now().UTC().Format("2006-01-02")

	// Bob is away today.
	_, err = server.db.CreateLeaveRecord(ctx, bobID, today, today, database.LeaveTypeLeave)
	require.NoError(t, err)

	// Alice is on support today.
	_, err = server.db.CreateRotaAssignment(ctx, today, aliceID, false, nil)
	require.NoError(t, err)

	resp, err := server.handleGetPresenceToday(ctx, &struct{}{})
	require.NoError(t, err)
	require.NotNil(t, resp)

	assert.Equal(t, today, resp.Body.Date)
	require.NotNil(t, resp.Body.Support)
	assert.Equal(t, aliceID, resp.Body.Support.ID)
	assert.False(t, resp.Body.SupportIsCover)

	// Bob must be in away list.
	awayIDs := make(map[string]struct{}, len(resp.Body.Away))
	for i := range resp.Body.Away {
		awayIDs[resp.Body.Away[i].ID] = struct{}{}
	}
	_, ok := awayIDs[bobID]
	assert.True(t, ok)

	// Alice and Charlie must be present.
	presentIDs := make(map[string]struct{}, len(resp.Body.Present))
	for i := range resp.Body.Present {
		presentIDs[resp.Body.Present[i].ID] = struct{}{}
	}
	_, ok = presentIDs[aliceID]
	assert.True(t, ok)
	_, ok = presentIDs[bobID]
	assert.False(t, ok)
}

func TestPresenceTodayEndpoint_RecurringWFHMember(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	require.NoError(t, server.db.SetTeamMemberPermanentWFH(ctx, aliceID))

	today := time.Now().UTC().Format("2006-01-02")
	_, err = server.db.CreateRotaAssignment(ctx, today, aliceID, false, nil)
	require.NoError(t, err)

	resp, err := server.handleGetPresenceToday(ctx, &struct{}{})
	require.NoError(t, err)
	require.NotNil(t, resp)

	wfhIDs := make(map[string]struct{}, len(resp.Body.WFH))
	for i := range resp.Body.WFH {
		wfhIDs[resp.Body.WFH[i].ID] = struct{}{}
	}
	_, ok := wfhIDs[aliceID]
	todayDate := time.Now()
	if todayDate.Weekday() >= time.Monday && todayDate.Weekday() <= time.Friday {
		assert.True(t, ok)
	} else {
		assert.False(t, ok)
	}

	presentIDs := make(map[string]struct{}, len(resp.Body.Present))
	for i := range resp.Body.Present {
		presentIDs[resp.Body.Present[i].ID] = struct{}{}
	}
	_, ok = presentIDs[aliceID]
	if todayDate.Weekday() >= time.Monday && todayDate.Weekday() <= time.Friday {
		assert.False(t, ok)
	} else {
		assert.True(t, ok)
	}
}

// apiTestMonthStart is the first day of the month the API tests use.
//
// The month is anchored to a Monday a week from now: the fixtures
// used hardcoded dates, and they fall out of the rota's rolling
// window as the clock moves on. A Monday keeps the weekdays the
// tests assume.
func apiTestMonthStart() time.Time {
	start := time.Now().UTC().AddDate(0, 0, 7)
	for start.Weekday() != time.Monday {
		start = start.AddDate(0, 0, 1)
	}
	return time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)
}

// apiTestDay returns the date n days into the API tests' month.
func apiTestDay(n int) string {
	return apiTestMonthStart().AddDate(0, 0, n).Format("2006-01-02")
}

func TestScheduleEndpoints(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	// Setup: Add team members
	_, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = server.db.AddTeamMember(ctx, "Charlie", "charlie@example.com", nil)
	require.NoError(t, err)

	t.Run("GenerateSchedule", func(t *testing.T) {
		input := &GenerateScheduleInput{}
		input.Body.StartDate = apiTestDay(0)
		input.Body.EndDate = apiTestDay(30)

		resp, err := server.handleGenerateSchedule(ctx, input)
		require.NoError(t, err)
		assert.Equal(t, "Schedule generated successfully", resp.Body.Message)

		// Verify assignments were created
		assignments, err := server.db.GetAssignmentsByDate(ctx, apiTestDay(0))
		require.NoError(t, err)
		assert.Len(t, assignments, 1)
	})
}

func TestLeaveEndpoints(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	// Setup: Add team members and generate schedule
	aliceID, _ := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	_, _ = server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	_, _ = server.db.AddTeamMember(ctx, "Charlie", "charlie@example.com", nil)

	_, err := server.maintenance.GenerateMissingDays(
		ctx,
		apiTestMonthStart(),
		apiTestMonthStart().AddDate(0, 0, 30),
	)
	require.NoError(t, err)

	t.Run("ReportLeaveCreatesARequest", func(t *testing.T) {
		input := &ReportLeaveInput{}
		input.Body.MemberID = aliceID
		input.Body.StartDate = apiTestDay(16)
		input.Body.EndDate = apiTestDay(16)

		resp, err := server.handleReportLeave(ctx, input)
		require.NoError(t, err)
		assert.NotEmpty(t, resp.Body.ProposalID)

		// A reported range is a request: no leave and no cover until
		// an admin approves it.
		leaves, err := server.db.GetLeaveRecords(ctx)
		require.NoError(t, err)
		assert.Empty(t, leaves, "a request must not create leave")

		assignments, err := server.db.GetAssignmentsByDate(ctx, apiTestDay(16))
		require.NoError(t, err)
		for _, a := range assignments {
			assert.False(t, a.IsCover, "a request must not assign a cover")
		}
	})

	t.Run("ReportLeaveWithLeaveType", func(t *testing.T) {
		// A client passing leave_type=conference must have the value
		// persisted on the row. This is the form-body coverage for the
		// new API field.
		input := &ReportLeaveInput{}
		input.Body.MemberID = aliceID
		input.Body.StartDate = apiTestDay(17)
		input.Body.EndDate = apiTestDay(17)
		input.Body.LeaveType = "conference"

		resp, err := server.handleReportLeave(ctx, input)
		require.NoError(t, err)

		got2, err := server.db.GetLeaveProposal(ctx, resp.Body.ProposalID)
		require.NoError(t, err)
		assert.Equal(t, "conference", got2.LeaveType,
			"leave_type=conference must persist on the request")
	})

	t.Run("ReportLeaveDefaultsToLeave", func(t *testing.T) {
		// A client that doesn't send leave_type (older clients, hand-rolled
		// curl) must have the row default to plain leave, matching the
		// previous behavior. This pins the API's backwards-compat
		// contract introduced with the leave_type field.
		input := &ReportLeaveInput{}
		input.Body.MemberID = aliceID
		input.Body.StartDate = apiTestDay(18)
		input.Body.EndDate = apiTestDay(18)
		input.Body.LeaveType = ""

		resp, err := server.handleReportLeave(ctx, input)
		require.NoError(t, err)

		got2, err := server.db.GetLeaveProposal(ctx, resp.Body.ProposalID)
		require.NoError(t, err)
		assert.Equal(t, "leave", got2.LeaveType,
			"a missing leave_type must default to plain leave")
	})

	t.Run("ReportLeaveRejectsBogusType", func(t *testing.T) {
		// An invalid leave_type must be coerced to plain leave rather
		// than produce a 500 — the DB CHECK constraint would otherwise
		// surface as an opaque driver failure.
		input := &ReportLeaveInput{}
		input.Body.MemberID = aliceID
		input.Body.StartDate = apiTestDay(22)
		input.Body.EndDate = apiTestDay(22)
		input.Body.LeaveType = "bogus"

		resp, err := server.handleReportLeave(ctx, input)
		require.NoError(t, err)

		got2, err := server.db.GetLeaveProposal(ctx, resp.Body.ProposalID)
		require.NoError(t, err)
		assert.Equal(t, "leave", got2.LeaveType,
			"an invalid leave_type must coerce to plain leave rather than 500")
	})

	t.Run("UpdateLeaveRecord", func(t *testing.T) {
		// The update path works on real leave, so create the row
		// directly — a reported range is a request until an admin
		// approves it.
		leaveID, err := server.db.CreateLeaveRecord(ctx, aliceID, apiTestDay(19), apiTestDay(21), database.LeaveTypeLeave)
		require.NoError(t, err)

		// Update the leave
		updateInput := &UpdateLeaveInput{ID: leaveID}
		updateInput.Body.MemberID = aliceID
		updateInput.Body.StartDate = apiTestDay(24)
		updateInput.Body.EndDate = apiTestDay(26)

		updateResp, err := server.handleUpdateLeave(ctx, updateInput)
		require.NoError(t, err)
		assert.Equal(t, "Leave record updated successfully", updateResp.Body.Message)
	})

	t.Run("DeleteLeaveRecord", func(t *testing.T) {
		// The delete path works on real leave, so create the row
		// directly — a reported range is a request until an admin
		// approves it.
		leaveID, err := server.db.CreateLeaveRecord(ctx, aliceID, apiTestDay(27), apiTestDay(28), database.LeaveTypeLeave)
		require.NoError(t, err)

		// Delete the leave
		deleteInput := &DeleteLeaveInput{ID: leaveID}
		deleteResp, err := server.handleDeleteLeave(ctx, deleteInput)
		require.NoError(t, err)
		assert.Equal(t, "Leave record deleted successfully", deleteResp.Body.Message)
	})
}

func TestCalendarEndpoints(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	// Setup: Add team member and generate schedule
	aliceID, _ := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	_, _ = server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)

	_, fillErr := server.maintenance.GenerateMissingDays(
		ctx,
		time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2024, 1, 31, 0, 0, 0, 0, time.UTC),
	)
	require.NoError(t, fillErr)

	t.Run("SubscribeCalendar", func(t *testing.T) {
		input := &SubscribeCalendarInput{}
		input.Body.MemberID = aliceID

		resp, err := server.handleSubscribeCalendar(ctx, input)
		require.NoError(t, err)
		assert.NotEmpty(t, resp.Body.Token)
		assert.Contains(t, resp.Body.CalendarURL, "/api/v1/calendar/")
		assert.Contains(t, resp.Body.CalendarURL, "/ics")
	})

	t.Run("GetICSFeed", func(t *testing.T) {
		// Generate schedule from today forward to ensure there are upcoming assignments.
		now := time.Now().UTC()
		startDate := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		endDate := startDate.AddDate(0, 0, 30)
		_, err := server.maintenance.GenerateMissingDays(ctx, startDate, endDate)
		require.NoError(t, err)

		// Select a member that definitely has an upcoming assignment to avoid time-sensitive flakes.
		futureAssignments, err := server.db.GetFutureAssignments(ctx)
		require.NoError(t, err)
		require.NotEmpty(t, futureAssignments)
		testMemberID := futureAssignments[0].MemberID

		// Then create subscription
		token, err := server.db.CreateCalendarSubscription(ctx, testMemberID)
		require.NoError(t, err)

		// Use the full router to properly handle URL parameters
		router := chi.NewRouter()
		router.Get("/api/v1/calendar/{token}/ics", server.handleCalendarICS)

		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/calendar/"+token+"/ics", nil)
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "text/calendar", w.Header().Get("Content-Type"))

		// Verify ICS content
		body := w.Body.String()
		assert.Contains(t, body, "BEGIN:VCALENDAR")
		assert.Contains(t, body, "BEGIN:VEVENT")
		assert.Contains(t, body, "END:VCALENDAR")
	})
}

// TestHUMAAPIIntegration tests the full HUMA API integration using humatest.
func TestHUMAAPIIntegration(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	api := humatest.Wrap(t, server.api)

	ctx := context.Background()
	sessionToken, err := server.createTestSession(ctx)
	require.NoError(t, err)

	t.Run("TeamAPI", func(t *testing.T) {
		// Test POST /api/v1/team
		resp := api.Post(
			"/api/v1/team",
			map[string]string{
				"name":  "John Doe",
				"email": "john@example.com",
			},
			"Cookie: session_token="+sessionToken,
		)
		assert.Equal(t, 200, resp.Code)
		var body map[string]any
		err := json.NewDecoder(resp.Body).Decode(&body)
		require.NoError(t, err)
		assert.NotEmpty(t, body["id"])
		assert.Equal(t, "Team member added successfully", body["message"])
	})

	t.Run("TeamAPIList", func(t *testing.T) {
		// Test GET /api/v1/team
		resp := api.Get(
			"/api/v1/team",
			"Cookie: session_token="+sessionToken,
		)
		assert.Equal(t, 200, resp.Code)
		var body map[string]any
		err := json.NewDecoder(resp.Body).Decode(&body)
		require.NoError(t, err)
		members := body["members"].([]any)
		assert.Len(t, members, 1)
	})

	t.Run("TeamAPIUpdate", func(t *testing.T) {
		// First, add a team member
		addResp := api.Post(
			"/api/v1/team",
			map[string]string{
				"name":  "Jane Doe",
				"email": "jane@example.com",
			},
			"Cookie: session_token="+sessionToken,
		)
		require.Equal(t, 200, addResp.Code)
		var addBody map[string]any
		err := json.NewDecoder(addResp.Body).Decode(&addBody)
		require.NoError(t, err)
		memberID := addBody["id"].(string)

		// Now update the team member
		updateResp := api.Put(
			"/api/v1/team/"+memberID,
			map[string]string{
				"name":  "Jane Smith",
				"email": "jane.smith@example.com",
			},
			"Cookie: session_token="+sessionToken,
		)
		assert.Equal(t, 200, updateResp.Code)
		var updateBody map[string]any
		err = json.NewDecoder(updateResp.Body).Decode(&updateBody)
		require.NoError(t, err)
		assert.Equal(t, "Team member updated successfully", updateBody["message"])
	})

	t.Run("TeamAPIDelete", func(t *testing.T) {
		// First, add a team member to delete
		addResp := api.Post(
			"/api/v1/team",
			map[string]string{
				"name":  "Bob Johnson",
				"email": "bob@example.com",
			},
			"Cookie: session_token="+sessionToken,
		)
		require.Equal(t, 200, addResp.Code)
		var addBody map[string]any
		err := json.NewDecoder(addResp.Body).Decode(&addBody)
		require.NoError(t, err)
		memberID := addBody["id"].(string)

		// Now delete the team member
		deleteResp := api.Delete(
			"/api/v1/team/"+memberID,
			"Cookie: session_token="+sessionToken,
		)
		assert.Equal(t, 200, deleteResp.Code)
		var deleteBody map[string]any
		err = json.NewDecoder(deleteResp.Body).Decode(&deleteBody)
		require.NoError(t, err)
		assert.Equal(t, "Team member deleted successfully", deleteBody["message"])
	})
}

// TestReportWFHTodayEndpoint_Approves pins the API contract for the
// "report WFH today" path. A session-authed POST to the new endpoint
// must:
//   - persist a row
//   - settle it inline (capacity available → approved)
//   - return the row with status=approved
//
// The endpoint does NOT accept a member_id — the member is resolved
// from the session (test@example.com via createTestContext).
func TestReportWFHTodayEndpoint_Approves(t *testing.T) {
	// Saturday-flake fix: ShouldSkipDate rejects weekends, so the
	// endpoint can't be called on a Saturday or Sunday.
	if now := time.Now().UTC().Weekday(); now == time.Saturday || now == time.Sunday {
		t.Skip("report-today endpoint refuses weekends; test requires today to be a business day")
	}

	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	testID, err := server.db.AddTeamMember(ctx, "Test User", "test@example.com", nil)
	require.NoError(t, err)
	_, err = server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	resp, err := server.handleReportWFHToday(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, testID, resp.Body.MemberID,
		"the response row must be for the session member")
	assert.Equal(t, database.WFHStatusApproved, resp.Body.Status,
		"with capacity available, ReportToday must settle the row to approved")

	today := time.Now().UTC().Format("2006-01-02")
	assert.Equal(t, today, resp.Body.Date)

	// Row is persisted.
	rows, err := server.db.GetWFHRequestsByDate(ctx, today)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, database.WFHStatusApproved, rows[0].Status)
}

// TestReportWFHTodayEndpoint_DeniedAtFloor pins the policy decision
// at the API layer: capacity-floor denial returns the row with
// status=denied (not a 4xx). The user opted in, the system enforced
// the floor — the response surfaces that distinction.
func TestReportWFHTodayEndpoint_DeniedAtFloor(t *testing.T) {
	// Saturday-flake fix: see TestReportWFHTodayEndpoint_Approves.
	if now := time.Now().UTC().Weekday(); now == time.Saturday || now == time.Sunday {
		t.Skip("report-today endpoint refuses weekends; test requires today to be a business day")
	}

	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	_, err := server.db.AddTeamMember(ctx, "Test User", "test@example.com", nil)
	require.NoError(t, err)

	resp, err := server.handleReportWFHToday(ctx, nil)
	require.NoError(t, err,
		"denied-by-capacity must not surface as a 4xx — the row was persisted")
	assert.Equal(t, database.WFHStatusDenied, resp.Body.Status)
}

// TestReportWFHTodayEndpoint_DuplicateReturns409 pins the
// duplicate-handling contract: a second call when a row already
// exists for today must return 409 (mapped from ErrWFHDuplicateRequest
// via the shared WFHErrorFor table).
func TestReportWFHTodayEndpoint_DuplicateReturns409(t *testing.T) {
	// Saturday-flake fix: see TestReportWFHTodayEndpoint_Approves.
	if now := time.Now().UTC().Weekday(); now == time.Saturday || now == time.Sunday {
		t.Skip("report-today endpoint refuses weekends; test requires today to be a business day")
	}

	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	_, err := server.db.AddTeamMember(ctx, "Test User", "test@example.com", nil)
	require.NoError(t, err)
	_, err = server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	_, err = server.handleReportWFHToday(ctx, nil)
	require.NoError(t, err)

	_, err = server.handleReportWFHToday(ctx, nil)
	require.Error(t, err)
	assert.Equal(t, http.StatusConflict, statusOf(t, err),
		"a duplicate report-today must surface as 409 Conflict")
}

// TestReportWFHTodayEndpoint_QuotaExhaustedReturns422 pins the
// quota-exhaustion contract: the request is rejected with 422
// (mapped from the new ErrWFHQuotaExhausted sentinel). No row is
// created when the quota gate fires.
func TestReportWFHTodayEndpoint_QuotaExhaustedReturns422(t *testing.T) {
	// Quota-exhaustion must be reachable from any weekday today. The
	// production default (2 days/period) couples the test to the
	// period's remaining weekday count, which is fragile (e.g. on a
	// Thursday only one future weekday fits before the period rolls
	// over). Tighten to 1 day/period for this test so a single burn
	// is enough to exhaust the quota deterministically.
	t.Setenv("WFH_MAX_DAYS_PER_PERIOD", "1")

	// Anchor the period on today, so the current period is always
	// [today .. today+13]: every day the burn loop picks after today
	// is both in the future and inside the period. With the
	// production anchor the period ends on a Sunday, and on a Sunday
	// it holds no future weekday at all — the burn loop then walked
	// into the next period and the quota was never exhausted.
	now := time.Now().UTC()
	t.Setenv("WFH_PERIOD_ANCHOR",
		time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).Format("2006-01-02"))

	// Widen the period to 14 days so the period always contains a
	// future weekday regardless of which weekday today lands on.
	// With the production 7-day period, today=Friday (period ends
	// Saturday) has no future weekday inside the period and the
	// burn loop below fails its `require.True(burned)` assertion.
	// 14 days is enough to span any two consecutive weekdays across
	// every day-of-week case.
	t.Setenv("WFH_PERIOD_DAYS", "14")

	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	testID, err := server.db.AddTeamMember(ctx, "Test User", "test@example.com", nil)
	require.NoError(t, err)
	_, err = server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// Burn one weekday strictly after today, inside today's quota
	// period. The "strictly after today" rules out the
	// duplicate-date branch so the ReportToday call below hits the
	// quota-exhausted branch.
	today := time.Now().UTC()
	periodStart, periodEnd, pErr := server.wfhService.ComputePeriodBounds(today)
	require.NoError(t, pErr)

	var burned bool
	for d := today.AddDate(0, 0, 1); !d.After(periodEnd); d = d.AddDate(0, 0, 1) {
		// The loop is bounded by periodEnd above; this guard makes
		// the failure explicit instead of letting a row land in the
		// next period, where it would not count towards the quota.
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		req, cErr := server.db.CreateWFHRequest(ctx, testID, d.Format("2006-01-02"))
		require.NoError(t, cErr)
		require.NoError(t, server.db.UpdateWFHRequestStatus(ctx, req.ID, database.WFHStatusApproved))
		burned = true
		break
	}
	require.True(t, burned,
		"test setup needs at least one future weekday in today's period; today=%s period=[%s..%s]",
		today.Format("2006-01-02"), periodStart.Format("2006-01-02"), periodEnd.Format("2006-01-02"))

	_, err = server.handleReportWFHToday(ctx, nil)
	require.Error(t, err)
	assert.Equal(t, http.StatusUnprocessableEntity, statusOf(t, err),
		"quota-exhausted must surface as 422")
}
