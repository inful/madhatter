package calendar

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
	holidayDate := time.Now().UTC().AddDate(0, 0, 3)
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

	holidayDate := time.Now().UTC().AddDate(0, 0, 3)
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
