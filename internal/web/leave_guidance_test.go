package web

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/wfh"
	"github.com/stretchr/testify/require"
)

// guidanceDay is a Monday, so the weekend-skipping logic is exercised
// by the ranges around it rather than by the day itself.
const guidanceDay = "2026-12-21"

// guidanceHolidayLookup marks the listed dates as holidays and nothing
// else.
type guidanceHolidayLookup struct{ holidays map[string]string }

func (l guidanceHolidayLookup) GetHoliday(dateStr string) (string, bool) {
	name, ok := l.holidays[dateStr]
	return name, ok
}

// setupGuidanceHandler builds a handler with the WFH service and the
// holiday lookup the guidance engine reads.
func setupGuidanceHandler(t *testing.T, holidays map[string]string) (*database.DB, *Handler, func()) {
	t.Helper()

	db, h, cleanup := setupLeaveTestDB(t)
	h.wfhService = wfh.NewService(db, wfh.Config{Enabled: true, MinOnsitePercentage: 50, MinOnsiteAbsolute: 1})
	h.holidayLookup = guidanceHolidayLookup{holidays: holidays}
	return db, h, cleanup
}

// addGuidanceMember adds an active team member and returns its id.
func addGuidanceMember(t *testing.T, db *database.DB, name string) string {
	t.Helper()

	id, err := db.AddTeamMember(context.Background(), name, name+"@example.com", nil)
	require.NoError(t, err)
	return id
}

func TestBuildGuidance_CountsApprovedLeaveAndWFH(t *testing.T) {
	// Arrange — four active members, one of them on WFH and one on
	// approved leave.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t, nil)
	defer cleanup()

	alice := addGuidanceMember(t, db, "Alice")
	bob := addGuidanceMember(t, db, "Bob")
	carol := addGuidanceMember(t, db, "Carol")
	addGuidanceMember(t, db, "Dave")

	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, alice, guidanceDay, time.Now().UTC()))
	_, err := db.CreateLeaveRecord(ctx, bob, guidanceDay, guidanceDay, database.LeaveTypeLeave)
	require.NoError(t, err)

	// Act
	days, err := h.buildGuidance(ctx, GuidanceInput{
		MemberID:  carol,
		StartDate: guidanceDay,
		EndDate:   guidanceDay,
	})

	// Assert — only Carol and Dave are on site.
	require.NoError(t, err)
	require.Len(t, days, 1)
	require.Equal(t, 2, days[0].OnSite)
}

func TestBuildGuidance_FloorComesFromWFHConfig(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t, nil)
	defer cleanup()

	carol := addGuidanceMember(t, db, "Carol")
	addGuidanceMember(t, db, "Dave")
	addGuidanceMember(t, db, "Erin")
	addGuidanceMember(t, db, "Frank")

	// Act
	days, err := h.buildGuidance(ctx, GuidanceInput{
		MemberID:  carol,
		StartDate: guidanceDay,
		EndDate:   guidanceDay,
	})

	// Assert — the floor is the WFH service's own minimum.
	require.NoError(t, err)
	require.Len(t, days, 1)
	require.Equal(t, h.wfhService.MinOnsiteCount(4), days[0].Floor)
}

func TestBuildGuidance_ThisProposalBreaksFloor(t *testing.T) {
	// Arrange — two members on site and a floor of two, so one more
	// absence drops the day under the floor.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t, nil)
	defer cleanup()

	alice := addGuidanceMember(t, db, "Alice")
	bob := addGuidanceMember(t, db, "Bob")
	carol := addGuidanceMember(t, db, "Carol")
	addGuidanceMember(t, db, "Dave")

	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, alice, guidanceDay, time.Now().UTC()))
	_, err := db.CreateLeaveRecord(ctx, bob, guidanceDay, guidanceDay, database.LeaveTypeLeave)
	require.NoError(t, err)

	// Act — Carol takes the day.
	days, err := h.buildGuidance(ctx, GuidanceInput{
		MemberID:  carol,
		StartDate: guidanceDay,
		EndDate:   guidanceDay,
	})

	// Assert
	require.NoError(t, err)
	require.Len(t, days, 1)
	require.Equal(t, GuidanceVerdictBelowFloor, days[0].Verdict)
	require.Equal(t, days[0].Floor-1, days[0].OnSiteAfter)
}

func TestBuildGuidance_OtherPendingProposalsCauseWarn(t *testing.T) {
	// Arrange — six active members, one on WFH and one on leave leaves
	// four on site against a floor of three. Carol's own proposal still
	// fits, but Dave's pending proposal would push the day under.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t, nil)
	defer cleanup()

	alice := addGuidanceMember(t, db, "Alice")
	bob := addGuidanceMember(t, db, "Bob")
	carol := addGuidanceMember(t, db, "Carol")
	dave := addGuidanceMember(t, db, "Dave")
	addGuidanceMember(t, db, "Erin")
	addGuidanceMember(t, db, "Frank")

	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, alice, guidanceDay, time.Now().UTC()))
	_, err := db.CreateLeaveRecord(ctx, bob, guidanceDay, guidanceDay, database.LeaveTypeLeave)
	require.NoError(t, err)

	carolProposal, err := db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  carol,
		StartDate: guidanceDay,
		EndDate:   guidanceDay,
	})
	require.NoError(t, err)
	_, err = db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  dave,
		StartDate: guidanceDay,
		EndDate:   guidanceDay,
	})
	require.NoError(t, err)

	// Act
	days, err := h.buildGuidance(ctx, GuidanceInput{
		MemberID:          carol,
		StartDate:         guidanceDay,
		EndDate:           guidanceDay,
		ExcludeProposalID: carolProposal,
	})

	// Assert
	require.NoError(t, err)
	require.Len(t, days, 1)
	require.Equal(t, GuidanceVerdictWarn, days[0].Verdict)
	require.Equal(t, 1, days[0].PendingOthers)
}

func TestBuildGuidance_SameMemberTwoPendingProposalsCountOnce(t *testing.T) {
	// Arrange — Carol filed two proposals covering the same day, which
	// is one absence, not two.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t, nil)
	defer cleanup()

	alice := addGuidanceMember(t, db, "Alice")
	bob := addGuidanceMember(t, db, "Bob")
	carol := addGuidanceMember(t, db, "Carol")
	addGuidanceMember(t, db, "Dave")
	addGuidanceMember(t, db, "Erin")
	addGuidanceMember(t, db, "Frank")

	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, alice, guidanceDay, time.Now().UTC()))
	_, err := db.CreateLeaveRecord(ctx, bob, guidanceDay, guidanceDay, database.LeaveTypeLeave)
	require.NoError(t, err)

	for _, end := range []string{guidanceDay, "2026-12-22"} {
		_, err = db.CreateLeaveProposal(ctx, database.LeaveProposal{
			MemberID:  carol,
			StartDate: guidanceDay,
			EndDate:   end,
		})
		require.NoError(t, err)
	}

	// Act — the proposal under evaluation is Bob's, who is already on
	// leave that day.
	bobProposal, err := db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  bob,
		StartDate: guidanceDay,
		EndDate:   guidanceDay,
	})
	require.NoError(t, err)

	days, err := h.buildGuidance(ctx, GuidanceInput{
		MemberID:          bob,
		StartDate:         guidanceDay,
		EndDate:           guidanceDay,
		ExcludeProposalID: bobProposal,
	})

	// Assert
	require.NoError(t, err)
	require.Len(t, days, 1)
	require.Equal(t, 1, days[0].PendingOthers)
}

func TestBuildGuidance_SkipsWeekendsAndHolidays(t *testing.T) {
	// Arrange — the range covers a Saturday, a Sunday and a holiday.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t, map[string]string{guidanceDay: "Bank Holiday"})
	defer cleanup()

	carol := addGuidanceMember(t, db, "Carol")

	// Act
	days, err := h.buildGuidance(ctx, GuidanceInput{
		MemberID:  carol,
		StartDate: "2026-12-19",
		EndDate:   "2026-12-22",
	})

	// Assert — only Tuesday is a business day.
	require.NoError(t, err)
	require.Len(t, days, 1)
	require.Equal(t, "2026-12-22", days[0].Date)
}
