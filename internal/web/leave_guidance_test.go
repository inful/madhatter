package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/inful/madhatter/internal/wfh"
	"github.com/stretchr/testify/require"
)

// guidanceDay is a business day on or after today, so the WFH row the
// fixtures create is accepted and the day never falls into the past.
// A fixed date would start failing the build as the calendar moves on.
var guidanceDay = testutil.NextBusinessDay(time.Now().UTC()).Format("2006-01-02")

// guidanceHolidayLookup marks the listed dates as holidays and nothing
// else.
type guidanceHolidayLookup struct{ holidays map[string]string }

func (l guidanceHolidayLookup) GetHoliday(dateStr string) (string, bool) {
	name, ok := l.holidays[dateStr]
	return name, ok
}

// setupGuidanceHandler builds a handler with the WFH service and the
// holiday lookup the guidance engine reads.
func setupGuidanceHandler(t *testing.T) (*database.DB, *Handler, func()) {
	t.Helper()

	db, h, cleanup := setupLeaveTestDB(t)
	h.wfhService = wfh.NewService(db, wfh.Config{Enabled: true, MinOnsitePercentage: 50, MinOnsiteAbsolute: 1})
	h.holidayLookup = guidanceHolidayLookup{holidays: map[string]string{}}
	return db, h, cleanup
}

// addGuidanceMember adds an active team member and returns its id.
//
// The address is built from the name, so it has to be an address: a
// display name with a space in it ("Remote One") is not one, and the
// storage layer refuses it — the same rule the web form applies.
func addGuidanceMember(t *testing.T, db *database.DB, name string) string {
	t.Helper()

	local := strings.ToLower(strings.ReplaceAll(name, " ", "-"))
	id, err := db.AddTeamMember(context.Background(), name, local+"@example.com", nil)
	require.NoError(t, err)
	return id
}

func TestBuildGuidance_CountsApprovedLeaveAndWFH(t *testing.T) {
	// Arrange — four active members, one of them on WFH and one on
	// approved leave.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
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
	db, h, cleanup := setupGuidanceHandler(t)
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

	// Assert — the floor is the WFH service's own minimum, computed on
	// the on-site pool: all four members are on-site eligible.
	require.NoError(t, err)
	require.Len(t, days, 1)
	require.Equal(t, h.wfhService.MinOnsiteCount(4), days[0].Floor)
}

// TestBuildGuidance_FloorIgnoresPermanentlyRemoteMembers pins the pool
// the floor is computed on: the active members minus the ones who
// never come on site. The seat-cap picker and the dashboard both
// count that pool, so the guidance has to count it too.
//
// Ten active members, two of them permanently remote, a 50% floor:
// the enforced floor is ceil(8*0.5)=4, not ceil(10*0.5)=5. With the
// headcount the guidance demanded five people on site on a day the
// cap allows four — painting a permitted day red as "below floor".
func TestBuildGuidance_FloorIgnoresPermanentlyRemoteMembers(t *testing.T) {
	// Arrange — ten active members, two of them permanently remote.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	carol := addGuidanceMember(t, db, "Carol")
	for _, name := range []string{"Dave", "Erin", "Frank", "Grace", "Heidi", "Ivan", "Judy"} {
		addGuidanceMember(t, db, name)
	}
	remoteOne := addGuidanceMember(t, db, "Remote One")
	require.NoError(t, db.SetTeamMemberPermanentWFH(ctx, remoteOne))
	remoteTwo := addGuidanceMember(t, db, "Remote Two")
	require.NoError(t, db.SetTeamMemberPermanentWFH(ctx, remoteTwo))

	// Act
	days, err := h.buildGuidance(ctx, GuidanceInput{
		MemberID:  carol,
		StartDate: guidanceDay,
		EndDate:   guidanceDay,
	})

	// Assert — the floor is the pool's floor (8 eligible members).
	require.NoError(t, err)
	require.Len(t, days, 1)
	require.Equal(t, 4, days[0].Floor,
		"the floor must be computed on the on-site pool, not the whole headcount")
}

func TestBuildGuidance_ThisProposalBreaksFloor(t *testing.T) {
	// Arrange — two members on site and a floor of two, so one more
	// absence drops the day under the floor.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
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
	db, h, cleanup := setupGuidanceHandler(t)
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

	_, err = db.CreateLeaveProposal(ctx, database.LeaveProposal{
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
		MemberID:  carol,
		StartDate: guidanceDay,
		EndDate:   guidanceDay,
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
	db, h, cleanup := setupGuidanceHandler(t)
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

	// The second proposal runs a day past the first, so the two overlap
	// and Carol is absent once. The day is derived from guidanceDay:
	// a fixed date would start failing the build as the calendar moves
	// on.
	guidanceStart, err := time.Parse("2006-01-02", guidanceDay)
	require.NoError(t, err)
	secondEnd := guidanceStart.AddDate(0, 0, 1).Format("2006-01-02")

	for _, end := range []string{guidanceDay, secondEnd} {
		_, err = db.CreateLeaveProposal(ctx, database.LeaveProposal{
			MemberID:  carol,
			StartDate: guidanceDay,
			EndDate:   end,
		})
		require.NoError(t, err)
	}

	// Act — the request under evaluation is Bob's, who is already on
	// leave that day.
	_, err = db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  bob,
		StartDate: guidanceDay,
		EndDate:   guidanceDay,
	})
	require.NoError(t, err)

	days, err := h.buildGuidance(ctx, GuidanceInput{
		MemberID:  bob,
		StartDate: guidanceDay,
		EndDate:   guidanceDay,
	})

	// Assert
	require.NoError(t, err)
	require.Len(t, days, 1)
	require.Equal(t, 1, days[0].PendingOthers)
}

func TestBuildGuidance_SkipsWeekendsAndHolidays(t *testing.T) {
	// Arrange — the range covers a Saturday, a Sunday and a holiday.
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	carol := addGuidanceMember(t, db, "Carol")

	// A Monday, so the range can start on the Saturday before it and
	// run to the Tuesday after it.
	monday := nextMonday(t)
	saturday := monday.AddDate(0, 0, -2)
	tuesday := monday.AddDate(0, 0, 1)
	h.holidayLookup = guidanceHolidayLookup{holidays: map[string]string{
		tuesday.Format("2006-01-02"): "Bank Holiday",
	}}

	// Act
	days, err := h.buildGuidance(ctx, GuidanceInput{
		MemberID:  carol,
		StartDate: saturday.Format("2006-01-02"),
		EndDate:   tuesday.Format("2006-01-02"),
	})

	// Assert — only the Monday is a business day.
	require.NoError(t, err)
	require.Len(t, days, 1)
	require.Equal(t, monday.Format("2006-01-02"), days[0].Date)
}

// nextMonday is the next Monday strictly after today.
func nextMonday(t *testing.T) time.Time {
	t.Helper()

	now := time.Now().UTC()
	days := (1 - int(now.Weekday()) + 7) % 7
	if days == 0 {
		days = 7
	}
	return testutil.NextBusinessDay(now.AddDate(0, 0, days))
}
