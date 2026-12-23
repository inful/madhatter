package calendar

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// icsUIDs returns the UID property values of a serialized ICS.
func icsUIDs(ics string) []string {
	var uids []string
	for line := range strings.SplitSeq(ics, "\n") {
		trimmed := strings.TrimRight(line, "\r")
		if value, ok := strings.CutPrefix(trimmed, "UID:"); ok {
			uids = append(uids, value)
		}
	}
	return uids
}

// TestGenerateICalForTokenWithOptions_IncludesOwnLeaveEvents pins the
// leave events on the per-member feed. The feed used to carry duty
// days, WFH days and birthdays only — the leave templates and the
// LEAVE_TEMPLATE_* env vars had nothing to render, so the operator's
// override never showed up. A member's own leave in the window must
// now appear as a VEVENT.
func TestGenerateICalForTokenWithOptions_IncludesOwnLeaveEvents(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// Alice is away for two days inside the lookahead window; Bob for
	// one. The member feed is Alice's: it carries her leave and not
	// Bob's.
	start := time.Now().UTC().AddDate(0, 0, 2)
	end := start.AddDate(0, 0, 1)
	_, err = db.CreateLeaveRecord(ctx, aliceID, start.Format("2006-01-02"), end.Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)
	_, err = db.CreateLeaveRecord(ctx, bobID, start.Format("2006-01-02"), start.Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)

	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	icsStr, err := GenerateICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{})
	require.NoError(t, err)

	assert.Contains(t, icsStr, "SUMMARY:Alice - Leave",
		"the member's own leave must appear in their feed")
	assert.Contains(t, icsStr, "DTSTART;VALUE=DATE:"+start.Format("20060102"),
		"the leave must start on the day the leave starts")
	assert.NotContains(t, icsStr, "SUMMARY:Bob - Leave",
		"another member's leave belongs on the team feed, not here")
}

// TestGenerateICalForTokenWithOptions_ExcludesRejectedLeave pins the
// negative case: a leave that was turned down is not an absence, so
// it must not show up on the feed.
func TestGenerateICalForTokenWithOptions_ExcludesRejectedLeave(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	leaveDate := time.Now().UTC().AddDate(0, 0, 2)
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, leaveDate.Format("2006-01-02"), leaveDate.Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, db.UpdateLeaveStatus(ctx, leaveID, "rejected"))

	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	icsStr, err := GenerateICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{})
	require.NoError(t, err)

	assert.NotContains(t, icsStr, "SUMMARY:Alice - Leave",
		"a rejected leave is not an absence and must not reach the feed")
}

// TestGenerateOthersICalForTokenWithOptions_IncludesOtherMembersLeave
// pins the leave events on the team feed: the rest of the team's leave
// in the window shows up, and the subscriber's own leave does not
// (that one is on their own feed).
func TestGenerateOthersICalForTokenWithOptions_IncludesOtherMembersLeave(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 0, 2)
	_, err = db.CreateLeaveRecord(ctx, aliceID, start.Format("2006-01-02"), start.Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)
	_, err = db.CreateLeaveRecord(ctx, bobID, start.Format("2006-01-02"), start.Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)

	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	icsStr, err := GenerateOthersICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{})
	require.NoError(t, err)

	assert.Contains(t, icsStr, "SUMMARY:Bob - Leave",
		"the rest of the team's leave must appear on the team feed")
	assert.NotContains(t, icsStr, "SUMMARY:Alice - Leave",
		"the subscriber's own leave is on their own feed, not the team feed")
}

// TestGenerateOthersICalForTokenWithOptions_IncludesHolidayEvents pins
// the holiday events on the team feed. A holiday can fall on a working
// day with no duty assignment at all, so the holidays come from the
// holiday lookup and the window — not from the rota.
func TestGenerateOthersICalForTokenWithOptions_IncludesHolidayEvents(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	// No rota assignment on this day — the holiday must still show.
	// The day must be a weekday: the feed's holiday events skip the
	// weekend, so a fixed offset from today broke the test twice a
	// week.
	holidayDate := nextWeekday(time.Now().UTC().AddDate(0, 0, 3))
	lookup := &stubHolidayLookup{holidays: map[string]string{
		holidayDate.Format("2006-01-02"): "Constitution Day",
	}}

	icsStr, err := GenerateOthersICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{HolidayLookup: lookup})
	require.NoError(t, err)

	assert.Contains(t, icsStr, "SUMMARY:Office Closed - Constitution Day",
		"a holiday in the window must appear on the team feed")
	assert.Contains(t, icsStr, "DTSTART;VALUE=DATE:"+holidayDate.Format("20060102"),
		"the holiday event must sit on the day the holiday falls")
}

// TestGenerateOthersICalForTokenWithOptions_HolidayTemplateOverrideApplies
// proves the operator's holiday template reaches the rendered feed —
// the whole point of the HOLIDAY_TEMPLATE_* env vars. The template
// also sees the presence snapshot of the holiday's own day.
func TestGenerateOthersICalForTokenWithOptions_HolidayTemplateOverrideApplies(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	textPath := filepath.Join(t.TempDir(), "holiday.txt.tmpl")
	require.NoError(t, writeFile(textPath, "CUSTOM HOLIDAY {{.Name}} on {{.Date}}"))

	holidayDate := nextWeekday(time.Now().UTC().AddDate(0, 0, 3))
	lookup := &stubHolidayLookup{holidays: map[string]string{
		holidayDate.Format("2006-01-02"): "Constitution Day",
	}}

	icsStr, err := GenerateOthersICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{
		HolidayLookup:           lookup,
		HolidayTemplateTextPath: textPath,
	})
	require.NoError(t, err)

	assert.Contains(t, icsStr, "CUSTOM HOLIDAY Constitution Day on "+holidayDate.Format("2006-01-02"),
		"the operator's holiday template must reach the rendered feed, with the snapshot of the holiday's own day")
}

// TestGenerateICalForTokenWithOptions_LeaveTemplateSeesStartDateSnapshot
// pins the snapshot a leave event carries: the one for the day the
// leave starts, not for the day the feed was built. The operator's
// leave template reads the day's presence from it.
func TestGenerateICalForTokenWithOptions_LeaveTemplateSeesStartDateSnapshot(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 0, 4)
	_, err = db.CreateLeaveRecord(ctx, aliceID, start.Format("2006-01-02"), start.AddDate(0, 0, 2).Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)

	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	textPath := filepath.Join(t.TempDir(), "leave.txt.tmpl")
	require.NoError(t, writeFile(textPath, "CUSTOM LEAVE {{.MemberName}} from {{.StartDate}} on {{.Date}}"))

	icsStr, err := GenerateICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{
		LeaveTemplateTextPath: textPath,
	})
	require.NoError(t, err)

	assert.Contains(t, icsStr,
		"CUSTOM LEAVE Alice from "+start.Format("2006-01-02")+" on "+start.Format("2006-01-02"),
		"the leave event must carry the snapshot of the day the leave starts")
}

// TestGenerateICalForTokenWithOptions_LeaveUIDsAreUniquePerRecord pins
// the UID of the leave events. The UID used to be built from the
// member name and the start date, so two leave rows that start on the
// same day produced the same UID — per RFC 5545 that is one event, and
// the second leave silently disappears from the subscriber's calendar.
func TestGenerateICalForTokenWithOptions_LeaveUIDsAreUniquePerRecord(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 0, 2)
	_, err = db.CreateLeaveRecord(ctx, aliceID, start.Format("2006-01-02"), start.Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)
	_, err = db.CreateLeaveRecord(ctx, aliceID, start.Format("2006-01-02"), start.Format("2006-01-02"), database.LeaveTypeConference)
	require.NoError(t, err)

	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	icsStr, err := GenerateICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{})
	require.NoError(t, err)

	uids := icsUIDs(icsStr)
	assert.Len(t, uids, 2, "the two leave rows must both reach the feed")
	unique := map[string]struct{}{}
	for _, uid := range uids {
		unique[uid] = struct{}{}
	}
	assert.Len(t, unique, 2, "the two leave events must carry distinct UIDs, got %v", uids)
}

// TestGenerateICalForTokenWithOptions_NoCoPresenceWriteForPastLeave
// pins the side effects of a public feed download. The leave query is
// an overlap query, so a leave that started before today and ends
// inside the window comes back with the feed — and building its
// snapshot wrote the co-presence history for that past day, from
// today's member list. An unauthenticated download must not write
// history.
func TestGenerateICalForTokenWithOptions_NoCoPresenceWriteForPastLeave(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// A leave that started five days ago and ends in five days: the
	// overlap query returns it, but its start date is in the past.
	start := time.Now().UTC().AddDate(0, 0, -5)
	end := time.Now().UTC().AddDate(0, 0, 5)
	_, err = db.CreateLeaveRecord(ctx, aliceID, start.Format("2006-01-02"), end.Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)

	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	_, err = GenerateICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{})
	require.NoError(t, err)

	assert.Equal(t, 0, countCoPresenceRows(t, db),
		"a feed download must not write co-presence history for a past day")
}

// countCoPresenceRows counts the rows in the co-presence history
// table. The calendar package has no method for it (it never writes
// the table), so the test reads it directly.
func countCoPresenceRows(t *testing.T, db *database.DB) int {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), "SELECT COUNT(*) FROM wfh_co_presence")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	require.True(t, rows.Next())
	var count int
	require.NoError(t, rows.Scan(&count))
	return count
}

// TestGenerateICalForTokenWithOptions_ExcludesLeaveStatusTheEngineNeverWrites
// pins the leave-status rule to the one the engine applies. The engine
// writes "pending" (the insert) and "assigned" (once a cover is found);
// "approved" is the leave-proposal status, not a leave record's, so a
// record in that state is not an absence the rota acts on.
func TestGenerateICalForTokenWithOptions_ExcludesLeaveStatusTheEngineNeverWrites(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	leaveDate := time.Now().UTC().AddDate(0, 0, 2)
	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, leaveDate.Format("2006-01-02"), leaveDate.Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, db.UpdateLeaveStatus(ctx, leaveID, "approved"))

	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	icsStr, err := GenerateICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{})
	require.NoError(t, err)

	assert.NotContains(t, icsStr, "SUMMARY:Alice - Leave",
		"a leave the engine does not treat as active is not an absence")
}

// TestGenerateOthersICalForTokenWithOptions_SkipsDepartedMembersLeave
// pins the team feed's handling of a leave row whose member is no
// longer active. The record used to render as "Unknown - Leave", so
// every subscriber's team calendar carried a junk all-day event for a
// colleague who had left.
func TestGenerateOthersICalForTokenWithOptions_SkipsDepartedMembersLeave(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 0, 2)
	_, err = db.CreateLeaveRecord(ctx, bobID, start.Format("2006-01-02"), start.Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)

	// Bob's login is deleted: the member row is deactivated and the
	// leave row stays.
	_, err = db.ExecContext(ctx, "UPDATE team_members SET is_active = 0 WHERE id = ?", bobID)
	require.NoError(t, err)

	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	icsStr, err := GenerateOthersICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{})
	require.NoError(t, err)

	assert.NotContains(t, icsStr, "Unknown - Leave",
		"a departed member's leave must be skipped, not named Unknown")
}

// TestGenerateICalForTokenWithOptions_LeaveWindowStopsAtTheRotaHorizon
// pins the window of the leave events to the rota's own horizon. The
// feed's lookahead is 90 days, but the rota only maintains 14: beyond
// that the feed published every absence date (and the leave type in
// the summary) for three months.
func TestGenerateICalForTokenWithOptions_LeaveWindowStopsAtTheRotaHorizon(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// Inside the rota horizon, and well beyond it.
	near := time.Now().UTC().AddDate(0, 0, 5)
	far := time.Now().UTC().AddDate(0, 0, 40)
	_, err = db.CreateLeaveRecord(ctx, aliceID, near.Format("2006-01-02"), near.Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)
	_, err = db.CreateLeaveRecord(ctx, aliceID, far.Format("2006-01-02"), far.Format("2006-01-02"), database.LeaveTypeConference)
	require.NoError(t, err)

	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	icsStr, err := GenerateICalForTokenWithOptions(ctx, db, token, 90, SupportCalendarOptions{})
	require.NoError(t, err)

	assert.Contains(t, icsStr, "SUMMARY:Alice - Leave",
		"a leave inside the rota horizon must reach the feed")
	assert.NotContains(t, icsStr, "SUMMARY:Alice - Conference",
		"a leave beyond the rota horizon must not reach the feed")
}

// TestGenerateOthersICalForTokenWithOptions_LeaveWindowStopsAtTheRotaHorizon
// is the team feed's half of the same rule: a colleague's absence
// dates are just as sensitive as the duty days.
func TestGenerateOthersICalForTokenWithOptions_LeaveWindowStopsAtTheRotaHorizon(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	near := time.Now().UTC().AddDate(0, 0, 5)
	far := time.Now().UTC().AddDate(0, 0, 40)
	_, err = db.CreateLeaveRecord(ctx, bobID, near.Format("2006-01-02"), near.Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)
	_, err = db.CreateLeaveRecord(ctx, bobID, far.Format("2006-01-02"), far.Format("2006-01-02"), database.LeaveTypeConference)
	require.NoError(t, err)

	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	icsStr, err := GenerateOthersICalForTokenWithOptions(ctx, db, token, 90, SupportCalendarOptions{})
	require.NoError(t, err)

	assert.Contains(t, icsStr, "SUMMARY:Bob - Leave",
		"a colleague's leave inside the rota horizon must reach the team feed")
	assert.NotContains(t, icsStr, "SUMMARY:Bob - Conference",
		"a colleague's leave beyond the rota horizon must not reach the team feed")
}
