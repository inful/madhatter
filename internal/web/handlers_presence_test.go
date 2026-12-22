package web

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupPresenceTestDB(t *testing.T) (*database.DB, func()) {
	t.Helper()

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "presence.db")

	db, err := database.New(dbPath)
	require.NoError(t, err)

	cleanup := func() {
		_ = db.Close()
	}

	return db, cleanup
}

func TestGetUpcomingPresenceFrom_SkipsNonBusinessDays(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	_, err = db.CreateLeaveRecord(ctx, bobID, "2024-01-08", "2024-01-08", database.LeaveTypeLeave)
	require.NoError(t, err)

	holidayChecker := func(date time.Time) bool {
		holiday := time.Date(2024, time.January, 9, 0, 0, 0, 0, time.UTC)
		return date.Equal(holiday)
	}

	handler := &Handler{db: db, holidayChecker: holidayChecker}
	start := time.Date(2024, time.January, 5, 0, 0, 0, 0, time.UTC)

	members, err := handler.db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	presence, err := handler.getUpcomingPresenceFrom(ctx, start, members)
	require.NoError(t, err)
	require.Len(t, presence, 10)

	require.Equal(t, "2024-01-05", presence[0].DateISO)
	require.Equal(t, "2024-01-08", presence[1].DateISO)
	require.Equal(t, "2024-01-10", presence[2].DateISO)
	require.Equal(t, "2024-01-11", presence[3].DateISO)
	require.Equal(t, "2024-01-12", presence[4].DateISO)
	require.Equal(t, "2024-01-15", presence[5].DateISO)
	require.Equal(t, "2024-01-16", presence[6].DateISO)
	require.Equal(t, "2024-01-17", presence[7].DateISO)
	require.Equal(t, "2024-01-18", presence[8].DateISO)
	require.Equal(t, "2024-01-19", presence[9].DateISO)

	require.Len(t, presence[0].Present, 2)
	require.Len(t, presence[1].Present, 1)
	require.Equal(t, "Alice", presence[1].Present[0].Name)
	require.Len(t, presence[1].Away, 1)
	require.Equal(t, "Bob", presence[1].Away[0].Member.Name)
}

func TestGetUpcomingPresenceFrom_ShowsSwapBadgeForSwappedAssignment(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// UTC: the presence list's days are the UTC days.
	start := testutil.NextBusinessDay(time.Now().UTC().AddDate(0, 0, 7))
	next := testutil.NextBusinessDay(start.AddDate(0, 0, 1))

	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, start.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, next.Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)

	swapID, err := db.CreateHatSwap(ctx, aliceAssignmentID, bobAssignmentID, aliceID, bobID)
	require.NoError(t, err)
	require.NoError(t, db.ExecuteSwap(ctx, swapID))

	handler := &Handler{db: db}
	members, err := handler.db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	presence, err := handler.getUpcomingPresenceFrom(ctx, start, members)
	require.NoError(t, err)
	require.NotEmpty(t, presence)

	require.Equal(t, start.Format("2006-01-02"), presence[0].DateISO)
	require.NotNil(t, presence[0].Assigned)
	assert.Equal(t, bobID, presence[0].Assigned.ID)
	assert.True(t, presence[0].AssignedSwapped)
	assert.Contains(t, presence[0].AssignedSwapInfo, "Accepted swap:")
	assert.Contains(t, presence[0].AssignedSwapInfo, "Alice")
	assert.Contains(t, presence[0].AssignedSwapInfo, "Bob")
}

func TestLoadCurrentUserPresenceStatus_SetsHatDayAndLeave(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	today := time.Now().UTC().Format("2006-01-02")
	tomorrow := testutil.NextBusinessDay(time.Now().AddDate(0, 0, 1)).Format("2006-01-02")
	_, err = db.CreateRotaAssignment(ctx, today, aliceID, false, nil)
	require.NoError(t, err)
	_, err = db.CreateRotaAssignment(ctx, tomorrow, aliceID, false, nil)
	require.NoError(t, err)

	_, err = db.CreateLeaveRecord(ctx, aliceID, today, today, database.LeaveTypeLeave)
	require.NoError(t, err)
	_, err = db.CreateWFHRequest(ctx, aliceID, tomorrow)
	require.NoError(t, err)

	handler := &Handler{db: db}
	data := map[string]any{}

	handler.loadCurrentUserPresenceStatus(ctx, data, "alice@example.com")

	assert.Equal(t, currentUserStatusOnLeave, data["CurrentUserPresenceStatus"])
	// On leave: HAT day badge is hidden, and the Next HAT day skips
	// the leave-reassigned day in favor of the next post-leave HAT.
	_, hasHAT := data["CurrentUserHasHATDay"]
	assert.False(t, hasHAT, "CurrentUserHasHATDay should not be set when on leave")
	assert.Equal(t, tomorrow, data["CurrentUserNextHATDay"])
	assert.Equal(t, tomorrow, data["CurrentUserNextWFHDay"])
	assert.Equal(t, today, data["CurrentUserNextLeaveDay"])
}

// TestLoadCurrentUserPresenceStatus_SharesTheWFHRows pins that the
// dashboard's two WFH consumers read the same rows: the on-site
// override buttons and the "next WFH day" both come from the
// member's WFH rows, which the loader fetches once and hands down.
func TestLoadCurrentUserPresenceStatus_SharesTheWFHRows(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// The row is inserted directly: the create helper refuses
	// weekends, and today must be the row's date for the on-site
	// button to show.
	today := time.Now().UTC().Format("2006-01-02")
	_, err = db.ExecContext(ctx,
		`INSERT INTO wfh_requests (id, member_id, date, status, origin, is_recurring) VALUES (?, ?, ?, 'approved', 'ad_hoc', 0)`,
		"wfh-today", aliceID, today)
	require.NoError(t, err)

	handler := &Handler{db: db}
	data := map[string]any{}

	handler.loadCurrentUserPresenceStatus(ctx, data, "alice@example.com")

	assert.Equal(t, true, data["CanSignalOnSiteToday"],
		"the on-site button must see the member's approved row today")
	assert.Equal(t, today, data["CurrentUserNextWFHDay"],
		"the next-WFH-day lookup must see the same row")
}

func TestLoadCurrentUserPresenceStatus_CoverDutyIsNextHAT(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// Pick three distinct future business days via the n-day helper
	// rather than the single-day snap. The original offsets 2/7/9
	// collided on the same Monday whenever the test ran on a
	// Saturday — +7 lands on a Saturday and snaps forward, +9 lands
	// directly on that Monday. UNIQUE(date, is_cover) on
	// rota_assignments rejects the duplicate is_cover=false row.
	//
	// NextBusinessDays returns distinct business days by walking
	// the cursor one business day at a time, so the cover/bob/alice
	// spread is reliable regardless of today's weekday.
	dates := testutil.NextBusinessDays(time.Now(), 3)
	coverDate := dates[0].Format("2006-01-02")
	bobOriginalDate := dates[1].Format("2006-01-02")
	aliceOwnHATDate := dates[2].Format("2006-01-02")

	bobAssignmentID, err := db.CreateRotaAssignment(ctx, bobOriginalDate, bobID, false, nil)
	require.NoError(t, err)
	_, err = db.CreateRotaAssignment(ctx, aliceOwnHATDate, aliceID, false, nil)
	require.NoError(t, err)

	// Alice is the cover for Bob on the earliest of the three dates.
	_, err = db.CreateRotaAssignment(ctx, coverDate, aliceID, true, &bobAssignmentID)
	require.NoError(t, err)

	handler := &Handler{db: db}
	data := map[string]any{}

	handler.loadCurrentUserPresenceStatus(ctx, data, "alice@example.com")

	// The cover duty comes first chronologically. A cover is on HAT
	// duty - just for someone else - so the cover date is the Next HAT.
	assert.Equal(t, coverDate, data["CurrentUserNextHATDay"])
}

func TestLoadCurrentUserPresenceStatus_CoverDutyToday_ShowsHATBadge(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// Bob's primary HAT day is today; Alice is the cover for Bob today.
	today := time.Now().UTC().Format("2006-01-02")
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, today, bobID, false, nil)
	require.NoError(t, err)
	_, err = db.CreateRotaAssignment(ctx, today, aliceID, true, &bobAssignmentID)
	require.NoError(t, err)

	handler := &Handler{db: db}
	data := map[string]any{}

	handler.loadCurrentUserPresenceStatus(ctx, data, "alice@example.com")

	// Alice is the cover today, so she has HAT status. The badge must
	// be shown - cover duty is HAT duty, just on behalf of someone else.
	assert.Equal(t, true, data["CurrentUserHasHATDay"])
	assert.Equal(t, today, data["CurrentUserNextHATDay"])
}

func TestLoadCurrentUserPresenceStatus_CoverDutyToday_OnLeave_StillHidesBadge(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// Bob's primary HAT day is today; Alice is the cover for Bob today,
	// and Alice is also on leave today. The cover assignment is stale
	// data in this case - the user cannot actually cover if they are on
	// leave - so the HAT badge is hidden and the status is "On leave".
	today := time.Now().UTC().Format("2006-01-02")
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, today, bobID, false, nil)
	require.NoError(t, err)
	_, err = db.CreateRotaAssignment(ctx, today, aliceID, true, &bobAssignmentID)
	require.NoError(t, err)
	_, err = db.CreateLeaveRecord(ctx, aliceID, today, today, database.LeaveTypeLeave)
	require.NoError(t, err)

	handler := &Handler{db: db}
	data := map[string]any{}

	handler.loadCurrentUserPresenceStatus(ctx, data, "alice@example.com")

	assert.Equal(t, currentUserStatusOnLeave, data["CurrentUserPresenceStatus"])
	_, hasHAT := data["CurrentUserHasHATDay"]
	assert.False(t, hasHAT, "HAT badge must be hidden when the user is on leave, even with a cover assignment")
	assert.Equal(t, today, data["CurrentUserNextLeaveDay"])
}

func TestLoadCurrentUserPresenceStatus_RejectedLeave_DoesNotHideHAT(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// Alice has a HAT day in the future and a leave for that day, but
	// the leave has been rejected - the reassignment was rolled back and
	// the original HAT day stands.
	hatDay := testutil.NextBusinessDay(time.Now().AddDate(0, 0, 1)).Format("2006-01-02")
	_, err = db.CreateRotaAssignment(ctx, hatDay, aliceID, false, nil)
	require.NoError(t, err)
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, hatDay, hatDay, database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, db.UpdateLeaveStatus(ctx, leaveID, "rejected"))

	handler := &Handler{db: db}
	data := map[string]any{}

	handler.loadCurrentUserPresenceStatus(ctx, data, "alice@example.com")

	// The rejected leave is not an active leave, so the HAT day stands.
	assert.Equal(t, hatDay, data["CurrentUserNextHATDay"])
	// And the next leave should be empty - a rejected leave with a future
	// date is not surfaced as an upcoming leave.
	_, hasLeave := data["CurrentUserNextLeaveDay"]
	assert.False(t, hasLeave, "rejected leave with future date should not be surfaced as upcoming leave")
}

func TestLoadCurrentUserPresenceStatus_AllLeaveDays_NoNextHAT(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// Two upcoming HAT days, both entirely covered by leave. The
	// offsets are computed via NextBusinessDays rather than the
	// legacy NextBusinessDay(time.Now().AddDate(0, 0, K)) +
	// NextBusinessDay(time.Now().AddDate(0, 0, K+1)) pattern,
	// which collapses to the same date when K crosses a weekend
	// boundary (today=Friday was the trigger here — K=1 lands on
	// Saturday and K=2 on Sunday, both rolling to Monday, tripping
	// the UNIQUE rota_assignments(date, is_cover) constraint).
	hatDays := testutil.NextBusinessDays(time.Now(), 2)
	firstHAT := hatDays[0].Format("2006-01-02")
	lastHAT := hatDays[1].Format("2006-01-02")
	_, err = db.CreateRotaAssignment(ctx, firstHAT, aliceID, false, nil)
	require.NoError(t, err)
	_, err = db.CreateRotaAssignment(ctx, lastHAT, aliceID, false, nil)
	require.NoError(t, err)

	// Leave spans from the first HAT day through the last.
	_, err = db.CreateLeaveRecord(ctx, aliceID, firstHAT, lastHAT, database.LeaveTypeLeave)
	require.NoError(t, err)

	handler := &Handler{db: db}
	data := map[string]any{}

	handler.loadCurrentUserPresenceStatus(ctx, data, "alice@example.com")

	_, hasNext := data["CurrentUserNextHATDay"]
	assert.False(t, hasNext, "Next HAT should not be set when every HAT day is on leave")
	assert.Equal(t, firstHAT, data["CurrentUserNextLeaveDay"])
}

func TestLoadCurrentUserPresenceStatus_SwapReflectedInNextHAT(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	aliceOriginal := testutil.NextBusinessDay(time.Now().AddDate(0, 0, 3)).Format("2006-01-02")
	bobOriginal := testutil.NextBusinessDay(time.Now().AddDate(0, 0, 7)).Format("2006-01-02")

	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, aliceOriginal, aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, bobOriginal, bobID, false, nil)
	require.NoError(t, err)

	swapID, err := db.CreateHatSwap(ctx, aliceAssignmentID, bobAssignmentID, aliceID, bobID)
	require.NoError(t, err)
	require.NoError(t, db.ExecuteSwap(ctx, swapID))

	handler := &Handler{db: db}
	data := map[string]any{}

	handler.loadCurrentUserPresenceStatus(ctx, data, "alice@example.com")

	// After the swap Alice's member_id is on Bob's original day, so the
	// Status card must surface the post-swap date, not her pre-swap one.
	assert.Equal(t, bobOriginal, data["CurrentUserNextHATDay"])
	assert.NotEqual(t, aliceOriginal, data["CurrentUserNextHATDay"])
}

func TestLoadCurrentUserPresenceStatus_NextWFHUsesEarliestUpcomingDate(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	nearDate := testutil.NextBusinessDay(time.Now().AddDate(0, 0, 1)).Format("2006-01-02")
	farDate := testutil.NextBusinessDay(time.Now().AddDate(0, 0, 7)).Format("2006-01-02")

	_, err = db.CreateWFHRequest(ctx, aliceID, nearDate)
	require.NoError(t, err)
	_, err = db.CreateWFHRequest(ctx, aliceID, farDate)
	require.NoError(t, err)

	handler := &Handler{db: db}
	data := map[string]any{}

	handler.loadCurrentUserPresenceStatus(ctx, data, "alice@example.com")

	assert.Equal(t, nearDate, data["CurrentUserNextWFHDay"])
}

func TestLoadCurrentUserPresenceStatus_NextWFHUpdatesAfterSettlement(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	nearDate := testutil.NextBusinessDay(time.Now().AddDate(0, 0, 1)).Format("2006-01-02")
	farDate := testutil.NextBusinessDay(time.Now().AddDate(0, 0, 7)).Format("2006-01-02")

	_, err = db.CreateWFHRequest(ctx, aliceID, nearDate)
	require.NoError(t, err)
	_, err = db.CreateWFHRequest(ctx, aliceID, farDate)
	require.NoError(t, err)

	requests, err := db.GetWFHRequestsByMember(ctx, aliceID)
	require.NoError(t, err)

	var nearRequestID string
	for i := range requests {
		if requests[i].Date == nearDate {
			nearRequestID = requests[i].ID
			break
		}
	}
	require.NotEmpty(t, nearRequestID)

	require.NoError(t, db.UpdateWFHRequestStatus(ctx, nearRequestID, database.WFHStatusDenied))

	handler := &Handler{db: db}
	data := map[string]any{}

	handler.loadCurrentUserPresenceStatus(ctx, data, "alice@example.com")

	assert.Equal(t, farDate, data["CurrentUserNextWFHDay"])
}

func TestLoadCurrentUserPresenceStatus_RecurringWFH(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	require.NoError(t, db.SetTeamMemberPermanentWFH(ctx, aliceID))

	today := time.Now().UTC().Format("2006-01-02")
	_, err = db.CreateRotaAssignment(ctx, today, aliceID, false, nil)
	require.NoError(t, err)

	handler := &Handler{db: db}
	data := map[string]any{}

	handler.loadCurrentUserPresenceStatus(ctx, data, "alice@example.com")

	now := time.Now()
	if now.Weekday() >= time.Monday && now.Weekday() <= time.Friday {
		assert.Equal(t, currentUserStatusWFH, data["CurrentUserPresenceStatus"])
	} else {
		assert.Equal(t, currentUserStatusOnSite, data["CurrentUserPresenceStatus"])
	}
	assert.Equal(t, true, data["CurrentUserHasHATDay"])
}

// TestLoadCurrentUserPresenceStatus_ConferenceLeaveShowsAtConference is
// the regression test for the "@conference" badge: when a member has a
// conference-tagged leave for today, the status badge must report
// "@conference", not the generic "On leave" string.
func TestLoadCurrentUserPresenceStatus_ConferenceLeaveShowsAtConference(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	today := time.Now().UTC().Format("2006-01-02")
	_, err = db.CreateLeaveRecord(ctx, aliceID, today, today, database.LeaveTypeConference)
	require.NoError(t, err)

	handler := &Handler{db: db}
	data := map[string]any{}

	handler.loadCurrentUserPresenceStatus(ctx, data, "alice@example.com")

	assert.Equal(t, currentUserStatusConference, data["CurrentUserPresenceStatus"],
		"conference leave must surface as @conference on the Today badge")
}

// TestLoadCurrentUserPresenceStatus_PlainLeaveStaysOnLeave pins the
// default behavior: a plain (non-conference) leave still surfaces as
// the original "On leave" string, so the existing UX is preserved for
// every row that predates the leave_type field.
func TestLoadCurrentUserPresenceStatus_PlainLeaveStaysOnLeave(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	today := time.Now().UTC().Format("2006-01-02")
	_, err = db.CreateLeaveRecord(ctx, aliceID, today, today, database.LeaveTypeLeave)
	require.NoError(t, err)

	handler := &Handler{db: db}
	data := map[string]any{}

	handler.loadCurrentUserPresenceStatus(ctx, data, "alice@example.com")

	assert.Equal(t, currentUserStatusOnLeave, data["CurrentUserPresenceStatus"],
		"plain leave must keep surfacing as On leave")
}

// TestGetUpcomingPresenceFrom_ConferenceLeaveTagsCell ensures the
// schedule-matrix cell carries the LeaveType so the template can swap
// the icon. The matrix's "Away" status stays — only the chip
// metadata changes.
func TestGetUpcomingPresenceFrom_ConferenceLeaveTagsCell(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// Pin a future Monday so the second business day (Tuesday) lands
	// at least one calendar day in the future (CreateLeaveRecord
	// rejects past dates).
	futureMonday := testutil.NextBusinessDay(time.Now().AddDate(0, 0, 14))
	for futureMonday.Weekday() != time.Monday {
		futureMonday = futureMonday.AddDate(0, 0, 1)
	}
	tuesday := futureMonday.AddDate(0, 0, 1)
	tuesdayStr := tuesday.Format("2006-01-02")

	// Alice = conference leave, Bob = plain leave — same day.
	_, err = db.CreateLeaveRecord(ctx, aliceID, tuesdayStr, tuesdayStr, database.LeaveTypeConference)
	require.NoError(t, err)
	_, err = db.CreateLeaveRecord(ctx, bobID, tuesdayStr, tuesdayStr, database.LeaveTypeLeave)
	require.NoError(t, err)

	handler := &Handler{db: db, holidayChecker: func(time.Time) bool { return false }}
	members, err := handler.db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	presence, err := handler.getUpcomingPresenceFrom(ctx, futureMonday, members)
	require.NoError(t, err)

	// Find the Tuesday column and check the per-member LeaveType
	// metadata by looking at the day's Away list.
	var tuesdayDay *presenceDay
	for i := range presence {
		if presence[i].DateISO == tuesdayStr {
			tuesdayDay = &presence[i]
			break
		}
	}
	require.NotNil(t, tuesdayDay, "Tuesday must appear in the upcoming presence")

	gotTypes := make(map[string]string)
	for _, away := range tuesdayDay.Away {
		gotTypes[away.Member.ID] = away.LeaveType
	}
	assert.Equal(t, database.LeaveTypeConference, gotTypes[aliceID],
		"Alice's Away entry must carry leave_type=conference")
	assert.Equal(t, database.LeaveTypeLeave, gotTypes[bobID],
		"Bob's Away entry must carry leave_type=leave")
}

// TestLoadCurrentUserPresenceStatus_WithdrawnRecurringWFH_ShowsOnSite
// regression test for the "withdrawn recurring WFH still shows as WFH"
// dashboard bug: when a member self-withdraws their approved recurring
// WFH row for today, the status badge must report "On-site", not "WFH".
// The contractual recurring weekday must not silently override the
// explicit withdrawal decision.
func TestLoadCurrentUserPresenceStatus_WithdrawnRecurringWFH_ShowsOnSite(t *testing.T) {
	now := time.Now()
	if now.Weekday() == time.Saturday || now.Weekday() == time.Sunday {
		t.Skip("test only runs on weekdays — IsRecurringWFHOn must fire")
	}

	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	// Permanent recurring WFH makes IsRecurringWFHOn(now) return true
	// regardless of which weekday the test runs on.
	require.NoError(t, db.SetTeamMemberPermanentWFH(ctx, aliceID))

	today := time.Now().UTC().Format("2006-01-02")
	// The materializer would normally insert this row; we seed it
	// directly so the test doesn't depend on the wfh service.
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, aliceID, today, time.Now().UTC()))

	// Locate the materialized row and withdraw it.
	rows, err := db.GetWFHRequestsByMember(ctx, aliceID)
	require.NoError(t, err)
	require.Len(t, rows, 1, "seed must produce exactly one row")
	require.NoError(t, db.WithdrawOwnWFHRequest(ctx, rows[0].ID, aliceID))

	handler := &Handler{db: db}
	data := map[string]any{}

	handler.loadCurrentUserPresenceStatus(ctx, data, "alice@example.com")

	// After the withdrawal, the member has no live WFH for today. The
	// contractual recurring weekday must not silently re-add them.
	assert.Equal(t, currentUserStatusOnSite, data["CurrentUserPresenceStatus"],
		"withdrawing today's recurring WFH must flip the status badge to On-site")
}

// TestGetUpcomingPresenceFrom_WithdrawnRecurringWFH_NotInWFHSet regression
// test for the same dashboard bug, on the schedule-matrix path. A member
// who has self-withdrawn their approved recurring WFH row for a given
// date must NOT appear in the WFH column for that date, even though
// the date matches their contractual recurring weekday.
func TestGetUpcomingPresenceFrom_WithdrawnRecurringWFH_NotInWFHSet(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupPresenceTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// Pick a known Monday at least a week in the future so the recurring
	// row passes the "not in the past" gate in CreateApprovedRecurringWFHRequest
	// AND the Tuesday we're targeting is a real weekday we can assert on.
	futureMonday := testutil.NextBusinessDay(time.Now().AddDate(0, 0, 14))
	for futureMonday.Weekday() != time.Monday {
		futureMonday = futureMonday.AddDate(0, 0, 1)
	}
	tuesday := futureMonday.AddDate(0, 0, 1)
	require.Equal(t, time.Tuesday, tuesday.Weekday())

	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, aliceID, database.RecurringWFHDays{
		Tuesday: true,
	}))

	tuesdayStr := tuesday.Format("2006-01-02")
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, aliceID, tuesdayStr, time.Now().UTC()))

	// Withdraw Alice's recurring row for Tuesday.
	allRows, err := db.GetWFHRequestsByMember(ctx, aliceID)
	require.NoError(t, err)
	require.Len(t, allRows, 1)
	require.NoError(t, db.WithdrawOwnWFHRequest(ctx, allRows[0].ID, aliceID))

	handler := &Handler{db: db, holidayChecker: func(time.Time) bool { return false }}
	members, err := handler.db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	presence, err := handler.getUpcomingPresenceFrom(ctx, futureMonday, members)
	require.NoError(t, err)
	require.NotEmpty(t, presence)

	// Find the Tuesday column.
	var tuesdayDay *presenceDay
	for i := range presence {
		if presence[i].DateISO == tuesdayStr {
			tuesdayDay = &presence[i]
			break
		}
	}
	require.NotNil(t, tuesdayDay, "Tuesday must appear in the upcoming presence")

	// Withdrawn recurring WFH must NOT place Alice in the WFH column.
	for _, m := range tuesdayDay.WFH {
		assert.NotEqual(t, aliceID, m.ID,
			"withdrawn recurring WFH must not surface in the WFH column for that date")
	}

	// And she MUST appear on-site instead (still active, not on leave).
	found := false
	for _, m := range tuesdayDay.Present {
		if m.ID == aliceID {
			found = true
			break
		}
	}
	assert.True(t, found,
		"member with withdrawn recurring WFH must surface on-site, not in WFH")

	// Sanity: Bob (no recurring pattern) must appear on-site too.
	bobOnSite := false
	for _, m := range tuesdayDay.Present {
		if m.ID == bobID {
			bobOnSite = true
			break
		}
	}
	assert.True(t, bobOnSite, "Bob (no recurring pattern) must appear on-site")
}
