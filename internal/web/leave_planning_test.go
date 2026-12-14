package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/require"
)

// planningBoardDay is the business day the board tests look at. A
// fixed date would start failing the build as the calendar moves on.
var planningBoardDay = testutil.NextBusinessDay(time.Now().UTC()).Format("2006-01-02")

// planningMonth is a month in the current year, well inside the
// planning horizon.
func planningMonth() string {
	return time.Now().UTC().Format("2006-01")
}

// firstBusinessDayOfMonth is the first business day of the month —
// the board's first column for a future month.
func firstBusinessDayOfMonth(t *testing.T, month string) string {
	t.Helper()

	// "2006-01-02" is year-month-day: Go's reference layout spells
	// the day "02", not "01".
	first, err := time.Parse("2006-01-02", month+"-01")
	require.NoError(t, err)
	return testutil.NextBusinessDay(first).Format("2006-01-02")
}

// findPlanningDay returns the day with the given date, or nil.
func findPlanningDay(month *PlanningMonth, date string) *PlanningDay {
	for i := range month.Days {
		if month.Days[i].Date == date {
			return &month.Days[i]
		}
	}
	return nil
}

// planningState returns the state a member has on the board's day.
func planningState(t *testing.T, month *PlanningMonth, memberID string) string {
	t.Helper()

	for i := range month.Rows {
		if month.Rows[i].MemberID != memberID {
			continue
		}
		for j := range month.Days {
			if month.Days[j].Date != planningBoardDay {
				continue
			}
			require.Less(t, j, len(month.Rows[i].Cells), "the row should have a cell per day")
			return month.Rows[i].Cells[j].State
		}
	}
	t.Fatalf("no cell for member %s on %s", memberID, planningBoardDay)
	return ""
}

func TestBuildPlanningMonth_CellsAndCounts(t *testing.T) {
	// Arrange — Alice is on approved leave, Bob has a pending
	// proposal, Carol is on approved WFH.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	alice := addGuidanceMember(t, db, "Alice")
	bob := addGuidanceMember(t, db, "Bob")
	carol := addGuidanceMember(t, db, "Carol")
	dave := addGuidanceMember(t, db, "Dave")

	day := planningBoardDay
	_, err := db.CreateLeaveRecord(ctx, alice, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, carol, day, time.Now().UTC()))
	_, err = db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  bob,
		StartDate: day,
		EndDate:   day,
	})
	require.NoError(t, err)

	// Act
	month, err := h.buildPlanningMonth(ctx, planningMonth())
	require.NoError(t, err)

	// Assert — the day exists in the month.
	found := findPlanningDay(month, day)
	require.NotNil(t, found, "the day should be in the month")

	// Bob and Dave are on site: Alice is on leave, Carol is on WFH,
	// and Bob's pending proposal is not reality yet.
	require.Equal(t, 2, found.OnSite)

	require.Equal(t, PlanningStateLeave, planningState(t, month, alice))
	require.Equal(t, PlanningStateProposed, planningState(t, month, bob))
	require.Equal(t, PlanningStateWFH, planningState(t, month, carol))
	require.Equal(t, PlanningStateOnSite, planningState(t, month, dave))
}

func TestBuildPlanningMonth_MarksBelowFloorDays(t *testing.T) {
	// Arrange — one active member and two pending proposals: the day
	// is below the floor once they are taken.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	alice := addGuidanceMember(t, db, "Alice")
	bob := addGuidanceMember(t, db, "Bob")

	day := planningBoardDay
	_, err := db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  alice,
		StartDate: day,
		EndDate:   day,
	})
	require.NoError(t, err)
	_, err = db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  bob,
		StartDate: day,
		EndDate:   day,
	})
	require.NoError(t, err)

	// Act
	month, err := h.buildPlanningMonth(ctx, planningMonth())
	require.NoError(t, err)

	// Assert
	found := findPlanningDay(month, day)
	require.NotNil(t, found)
	require.Equal(t, 2, found.PendingCount)
	require.True(t, found.BelowFloor, "two pending proposals take the day under the floor")
}

func TestBuildPlanningMonth_StartsAtTodayForCurrentMonth(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	addGuidanceMember(t, db, "Alice")

	// Act
	current, err := h.buildPlanningMonth(ctx, planningMonth())
	require.NoError(t, err)
	require.NotEmpty(t, current.Days)
	require.Equal(t, testutil.NextBusinessDay(time.Now().UTC()).Format("2006-01-02"), current.Days[0].Date,
		"the current month starts on the first business day")

	future, err := h.buildPlanningMonth(ctx, time.Now().UTC().AddDate(0, 2, 0).Format("2006-01"))
	require.NoError(t, err)
	require.NotEmpty(t, future.Days)
	require.Equal(t, firstBusinessDayOfMonth(t, future.Month), future.Days[0].Date,
		"a future month starts on its first business day")
}

func TestBuildPlanningMonth_RejectsMonthOutsideHorizon(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	addGuidanceMember(t, db, "Alice")

	// Act — a month before the current one is not navigable.
	_, err := h.buildPlanningMonth(ctx, time.Now().UTC().AddDate(0, -2, 0).Format("2006-01"))

	// Assert
	require.Error(t, err)
}

func TestHandleLeavePlanning_RequiresAuth(t *testing.T) {
	// Arrange — a raw request with no session.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	addGuidanceMember(t, db, "Alice")

	// Act
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/planning", nil)
	rr := httptest.NewRecorder()
	h.handleLeavePlanning(rr, req)

	// Assert — no board without a session.
	require.Equal(t, http.StatusUnauthorized, rr.Code)
}

func TestBuildPlanningMonth_CountsAPermanentlyRemoteMemberAsAbsent(t *testing.T) {
	// Arrange — a member who never comes on site is not in the office,
	// and the board has to count the same people the guidance does.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	permanent := addGuidanceMember(t, db, "Permanent")
	alice := addGuidanceMember(t, db, "Alice")
	addGuidanceMember(t, db, "Bob")

	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, permanent, database.RecurringWFHDays{
		Monday: true, Tuesday: true, Wednesday: true, Thursday: true, Friday: true,
	}))

	day := planningBoardDay
	_, err := db.CreateLeaveRecord(ctx, alice, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)

	// Act
	month, err := h.buildPlanningMonth(ctx, planningMonth())
	require.NoError(t, err)
	found := findPlanningDay(month, day)
	require.NotNil(t, found)

	// Assert — the board and the guidance agree.
	guidance, err := h.buildGuidance(ctx, GuidanceInput{
		MemberID:  permanent,
		StartDate: day,
		EndDate:   day,
	})
	require.NoError(t, err)
	require.Len(t, guidance, 1)
	require.Equal(t, guidance[0].OnSite, found.OnSite,
		"the board and the guidance must count the same people")
	require.Equal(t, 1, found.OnSite,
		"only the member who is in the office counts")
}

func TestBuildPlanningMonth_CountsOverlappingLeaveRowsOnce(t *testing.T) {
	// Arrange — two leave rows for the same person on the same day are
	// one absence, not two.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	alice := addGuidanceMember(t, db, "Alice")
	addGuidanceMember(t, db, "Bob")
	addGuidanceMember(t, db, "Carol")

	day := planningBoardDay
	_, err := db.CreateLeaveRecord(ctx, alice, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)
	_, err = db.CreateLeaveRecord(ctx, alice, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)

	// Act
	month, err := h.buildPlanningMonth(ctx, planningMonth())
	require.NoError(t, err)
	found := findPlanningDay(month, day)
	require.NotNil(t, found)

	// Assert — the board and the guidance agree.
	guidance, err := h.buildGuidance(ctx, GuidanceInput{
		MemberID:  alice,
		StartDate: day,
		EndDate:   day,
	})
	require.NoError(t, err)
	require.Len(t, guidance, 1)
	require.Equal(t, guidance[0].OnSite, found.OnSite,
		"the board and the guidance must count the same people")
	require.Equal(t, 2, found.OnSite,
		"the member with two overlapping rows is away once")
}
