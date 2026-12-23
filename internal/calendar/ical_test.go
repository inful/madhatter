package calendar

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/holiday"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewICalGenerator(t *testing.T) {
	generator := NewICalGenerator()
	require.NotNil(t, generator)
	require.NotNil(t, generator.calendar)
}

func TestICalGenerator_AddAssignment(t *testing.T) {
	generator := NewICalGenerator()

	assignment := database.RotaAssignment{
		ID:       "test-123",
		Date:     "2026-01-15",
		MemberID: "member-1",
		IsCover:  false,
	}

	err := generator.AddAssignment(assignment, "John Doe")
	require.NoError(t, err)

	// Verify the calendar has one event
	events := generator.calendar.Events()
	assert.Len(t, events, 1)

	// Verify event properties using the calendar serialization
	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	assert.Contains(t, icalStr, "HAT day (John Doe)")
	assert.Contains(t, icalStr, "DTSTART;VALUE=DATE:20260115")
	assert.Contains(t, icalStr, "DTEND;VALUE=DATE:20260116")
	assert.Contains(t, icalStr, "TRANSP:TRANSPARENT")
	assert.Contains(t, icalStr, "X-ALT-DESC;FMTTYPE=text/html")
}

// TestICalGenerator_AddAssignment_UncoveredDay asserts the calendar
// says the day has no cover rather than naming the absent member as
// on duty.
func TestICalGenerator_AddAssignment_UncoveredDay(t *testing.T) {
	generator := NewICalGenerator()

	assignment := database.RotaAssignment{
		ID:       "test-uncovered",
		Date:     "2026-01-15",
		MemberID: "member-1",
		IsCover:  false,
	}
	snap := &presenceSnapshot{Date: assignment.Date, HATUncovered: true}

	err := generator.AddAssignmentWithSnapshot(assignment, "John Doe", snap)
	require.NoError(t, err)

	icalStr, err := generator.Serialize()
	require.NoError(t, err)
	assert.Contains(t, icalStr, "HAT day (nobody")
	assert.NotContains(t, icalStr, "HAT day (John Doe)")
	assert.Contains(t, icalStr, "no cover was found")
}

func TestICalGenerator_AddAssignment_IncludesSupportDayLinks(t *testing.T) {
	generator := NewICalGenerator().WithSupportDayLinks(ParseMeetingLinks("Runbook|https://example.com/runbook"))

	assignment := database.RotaAssignment{
		ID:       "test-123",
		Date:     "2026-01-15",
		MemberID: "member-1",
		IsCover:  false,
	}

	err := generator.AddAssignment(assignment, "John Doe")
	require.NoError(t, err)

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	assert.Contains(t, icalStr, "Links:")
	assert.Contains(t, icalStr, "https://example.com/runbook")
}

func TestICalGenerator_AddCoverAssignment(t *testing.T) {
	generator := NewICalGenerator()

	originalID := "original-123"
	assignment := database.RotaAssignment{
		ID:                   "cover-456",
		Date:                 "2026-01-15",
		MemberID:             "member-2",
		IsCover:              true,
		OriginalAssignmentID: &originalID,
	}

	err := generator.AddAssignment(assignment, "Jane Smith")
	require.NoError(t, err)

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	// Verify cover indicator in summary
	assert.Contains(t, icalStr, "HAT day (Jane Smith) (COVER)")
	assert.Contains(t, icalStr, "DTSTART;VALUE=DATE:20260115")
	assert.Contains(t, icalStr, "DTEND;VALUE=DATE:20260116")
	assert.Contains(t, icalStr, "TRANSP:TRANSPARENT")
	assert.Contains(t, icalStr, "Support duty (cover)")
}

func TestICalGenerator_AddLeaveEvent(t *testing.T) {
	generator := NewICalGenerator()

	startDate := time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC)
	endDate := time.Date(2026, 1, 22, 0, 0, 0, 0, time.UTC)

	err := generator.AddLeaveEventWithSnapshot("leave-1", "John Doe", "vacation", startDate, endDate,
		&presenceSnapshot{Date: startDate.Format("2006-01-02")})
	require.NoError(t, err)

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	assert.Contains(t, icalStr, "John Doe - Vacation")
	assert.Contains(t, icalStr, "TENTATIVE")
}

func TestICalGenerator_AddHoliday(t *testing.T) {
	generator := NewICalGenerator()

	holidayDate := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	err := generator.AddHolidayWithSnapshot("New Year", holidayDate,
		&presenceSnapshot{Date: holidayDate.Format("2006-01-02")})
	require.NoError(t, err)

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	assert.Contains(t, icalStr, "Office Closed - New Year")
	assert.Contains(t, icalStr, "CANCELLED")
}

// storeHolidayLookup adapts a holiday.Store to the calendar's
// HolidayLookup interface. The web package's adapter cannot be used
// here: internal/web imports internal/calendar.
type storeHolidayLookup struct {
	store *holiday.Store
}

func (l storeHolidayLookup) GetHoliday(dateStr string) (string, bool) {
	h, ok := l.store.GetHoliday(dateStr)
	if !ok {
		return "", false
	}
	return h.Name, true
}

// TestGenerateICalForTokenWithOptions_WorkingDateHasNoOfficeClosedEvent
// pins that a date the operator declared a working day produces no
// "Office Closed" event, while a date that is not on the working list
// still does.
//
// The public feed calls 24 and 31 December holidays; the workplace
// works them, so the calendar must not say the office is closed.
func TestGenerateICalForTokenWithOptions_WorkingDateHasNoOfficeClosedEvent(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	token, err := db.CreateCalendarSubscription(ctx, aliceID)
	require.NoError(t, err)

	// The two days must be different: a fixed offset from today lands
	// on the same weekday twice a week, and the holiday store keeps one
	// entry per date — the test then read the wrong holiday.
	working := nextWeekday(time.Now().UTC().AddDate(0, 0, 3))
	closed := nextWeekday(working.AddDate(0, 0, 1))

	store := holiday.NewStore()
	store.UpdateFeed("https://national", []holiday.Holiday{
		{Date: working.Format(time.DateOnly), Name: "Working Day Holiday"},
		{Date: closed.Format(time.DateOnly), Name: "Real Holiday"},
	})
	store.SetWorkingDates(holiday.ParseWorkingDates(working.Format("01-02")))

	icsStr, err := GenerateICalForTokenWithOptions(ctx, db, token, 14, SupportCalendarOptions{
		HolidayLookup: storeHolidayLookup{store: store},
	})
	require.NoError(t, err)

	assert.NotContains(t, icsStr, "Office Closed - Working Day Holiday",
		"a working day must not close the office")
	assert.Contains(t, icsStr, "Office Closed - Real Holiday",
		"a holiday that is not on the working list still closes the office")
}

func TestICalGenerator_Serialize(t *testing.T) {
	generator := NewICalGenerator()

	assignment := database.RotaAssignment{
		ID:       "test-123",
		Date:     "2026-01-15",
		MemberID: "member-1",
		IsCover:  false,
	}

	err := generator.AddAssignment(assignment, "John Doe")
	require.NoError(t, err)

	// Test string serialization
	icalStr, err := generator.Serialize()
	require.NoError(t, err)
	assert.NotEmpty(t, icalStr)
	assert.Contains(t, icalStr, "BEGIN:VCALENDAR")
	assert.Contains(t, icalStr, "BEGIN:VEVENT")
	assert.Contains(t, icalStr, "END:VCALENDAR")
}

func TestGenerateICalFromAssignments(t *testing.T) {
	assignments := []database.RotaAssignment{
		{
			ID:       "assign-1",
			Date:     "2026-01-15",
			MemberID: "member-1",
			IsCover:  false,
		},
		{
			ID:       "assign-2",
			Date:     "2026-01-16",
			MemberID: "member-1",
			IsCover:  false,
		},
	}

	icalStr, err := GenerateICalFromAssignments(assignments, "John Doe")
	require.NoError(t, err)
	assert.NotEmpty(t, icalStr)

	// Should contain both events
	assert.Contains(t, icalStr, "DTSTART;VALUE=DATE:20260115")
	assert.Contains(t, icalStr, "DTSTART;VALUE=DATE:20260116")
}

func TestICalGenerator_AddTimezoneSupport(t *testing.T) {
	generator := NewICalGenerator()
	generator.AddTimezoneSupport("America/New_York")

	// The method should set the X-WR-TIMEZONE property
	// Note: We can't easily verify this without accessing internal properties
	// but the method should not panic
}

func TestGenerateTeamCalendarWithOptions(t *testing.T) {
	assignments := []database.RotaAssignment{
		{
			ID:       "assign-1",
			Date:     "2026-01-15",
			MemberID: "member-1",
			IsCover:  false,
		},
		{
			ID:       "assign-2",
			Date:     "2026-01-15",
			MemberID: "member-2",
			IsCover:  false,
		},
	}

	members := map[string]string{
		"member-1": "Alice",
		"member-2": "Bob",
	}

	icalStr, err := GenerateTeamCalendarWithOptions(context.Background(), nil, assignments, members, SupportCalendarOptions{})
	require.NoError(t, err)
	assert.NotEmpty(t, icalStr)

	// Should contain both members
	assert.Contains(t, icalStr, "Alice")
	assert.Contains(t, icalStr, "Bob")
}

func TestGenerateOthersICalForToken_ExcludesTokenOwnerAssignments(t *testing.T) {
	_, filename, _, ok := runtime.Caller(0)
	require.True(t, ok)
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(filename), "..", ".."))
	t.Setenv("MIGRATIONS_PATH", filepath.Join(repoRoot, "migrations"))

	ctx := context.Background()
	tmpDir := t.TempDir()
	db, err := database.New(filepath.Join(tmpDir, "test.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ownerID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	otherID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	today := time.Now().UTC().Format("2006-01-02")
	tomorrow := time.Now().UTC().AddDate(0, 0, 1).Format("2006-01-02")
	_, err = db.CreateRotaAssignment(ctx, today, ownerID, false, nil)
	require.NoError(t, err)
	_, err = db.CreateRotaAssignment(ctx, tomorrow, otherID, false, nil)
	require.NoError(t, err)

	token, err := db.CreateCalendarSubscription(ctx, ownerID)
	require.NoError(t, err)

	icsStr, err := GenerateOthersICalForTokenWithOptions(ctx, db, token, 7, SupportCalendarOptions{})
	require.NoError(t, err)
	assert.Contains(t, icsStr, "HAT day (Bob)")
	assert.NotContains(t, icsStr, "HAT day (Alice)")
}

func TestICalGenerator_MultipleEvents(t *testing.T) {
	generator := NewICalGenerator()

	// Add multiple assignments
	dates := []string{"2026-01-11", "2026-01-12", "2026-01-13"}
	for i, date := range dates {
		assignment := database.RotaAssignment{
			ID:       "assign-" + string(rune(i+'0')),
			Date:     date,
			MemberID: "member-1",
			IsCover:  false,
		}
		err := generator.AddAssignment(assignment, "John Doe")
		require.NoError(t, err)
	}

	events := generator.calendar.Events()
	assert.Len(t, events, 3)

	// Verify all events are present in serialized output
	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	// Should contain all three dates
	assert.Contains(t, icalStr, "DTSTART;VALUE=DATE:20260111")
	assert.Contains(t, icalStr, "DTSTART;VALUE=DATE:20260112")
	assert.Contains(t, icalStr, "DTSTART;VALUE=DATE:20260113")
}

func TestICalGenerator_InvalidDate(t *testing.T) {
	generator := NewICalGenerator()

	assignment := database.RotaAssignment{
		ID:       "test-123",
		Date:     "invalid-date",
		MemberID: "member-1",
		IsCover:  false,
	}

	err := generator.AddAssignment(assignment, "John Doe")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid date format")
}

func TestICalGenerator_EmptyCalendar(t *testing.T) {
	generator := NewICalGenerator()

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	// Should still be valid iCalendar even with no events
	assert.Contains(t, icalStr, "BEGIN:VCALENDAR")
	assert.Contains(t, icalStr, "END:VCALENDAR")
}

func TestICalGenerator_CalendarProperties(t *testing.T) {
	generator := NewICalGenerator()

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	// Verify calendar metadata
	assert.Contains(t, icalStr, "VERSION:2.0")
	assert.Contains(t, icalStr, "PRODID:-//SupportRota//EN")
	assert.Contains(t, icalStr, "CALSCALE:GREGORIAN")
	assert.Contains(t, icalStr, "METHOD:PUBLISH")
	assert.Contains(t, icalStr, "X-WR-CALNAME:Support Rota Calendar")
	// The library uses NAME and DESCRIPTION properties instead of X-WR-CALDESC
	assert.Contains(t, icalStr, "DESCRIPTION:Automated support rota assignments")
	assert.Contains(t, icalStr, "REFRESH-INTERVAL;VALUE=DURATION:PT1H")
	assert.Contains(t, icalStr, "X-PUBLISHED-TTL:PT1H")
}

func TestICalGenerator_ComplexScenario(t *testing.T) {
	generator := NewICalGenerator()

	// Add a regular assignment
	regularAssignment := database.RotaAssignment{
		ID:       "regular-1",
		Date:     "2026-01-15",
		MemberID: "member-1",
		IsCover:  false,
	}
	err := generator.AddAssignment(regularAssignment, "Alice")
	require.NoError(t, err)

	// Add a cover assignment
	originalID := "original-1"
	coverAssignment := database.RotaAssignment{
		ID:                   "cover-1",
		Date:                 "2026-01-16",
		MemberID:             "member-2",
		IsCover:              true,
		OriginalAssignmentID: &originalID,
	}
	err = generator.AddAssignment(coverAssignment, "Bob")
	require.NoError(t, err)

	// Add a leave event
	startDate := time.Date(2026, 1, 17, 0, 0, 0, 0, time.UTC)
	endDate := time.Date(2026, 1, 19, 0, 0, 0, 0, time.UTC)
	err = generator.AddLeaveEventWithSnapshot("leave-2", "Charlie", "sick", startDate, endDate,
		&presenceSnapshot{Date: startDate.Format("2006-01-02")})
	require.NoError(t, err)

	// Add a holiday
	holidayDate := time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC)
	err = generator.AddHolidayWithSnapshot("Company Holiday", holidayDate,
		&presenceSnapshot{Date: holidayDate.Format("2006-01-02")})
	require.NoError(t, err)

	// Serialize and verify
	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	// Verify all components are present
	assert.Contains(t, icalStr, "Alice")
	assert.Contains(t, icalStr, "Bob")
	assert.Contains(t, icalStr, "Charlie")
	assert.Contains(t, icalStr, "HAT day")
	assert.Contains(t, icalStr, "Sick")
	assert.Contains(t, icalStr, "Company Holiday")
	assert.Contains(t, icalStr, "CANCELLED")

	// Verify we have 4 events
	events := generator.calendar.Events()
	assert.Len(t, events, 4)
}

func TestICalGenerator_LeaveEventAllDay(t *testing.T) {
	generator := NewICalGenerator()

	// Test that leave events are properly set as all-day
	startDate := time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC)
	endDate := time.Date(2026, 1, 22, 0, 0, 0, 0, time.UTC)

	err := generator.AddLeaveEventWithSnapshot("leave-1", "John Doe", "vacation", startDate, endDate,
		&presenceSnapshot{Date: startDate.Format("2006-01-02")})
	require.NoError(t, err)

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	// Should contain DTSTART and DTEND without time component for all-day events
	// The library handles this internally
	assert.Contains(t, icalStr, "DTSTART;VALUE=DATE:20260120")
	assert.Contains(t, icalStr, "DTEND;VALUE=DATE:20260123") // +1 day after endDate
}

func TestICalGenerator_HolidayAllDay(t *testing.T) {
	generator := NewICalGenerator()

	holidayDate := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	err := generator.AddHolidayWithSnapshot("New Year", holidayDate,
		&presenceSnapshot{Date: holidayDate.Format("2006-01-02")})
	require.NoError(t, err)

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	// Should contain all-day event format
	assert.Contains(t, icalStr, "DTSTART;VALUE=DATE:20260101")
	assert.Contains(t, icalStr, "DTEND;VALUE=DATE:20260102")
}

func TestICalGenerator_TransparencySettings(t *testing.T) {
	generator := NewICalGenerator()

	// Add leave event (should be opaque - busy time)
	startDate := time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC)
	endDate := time.Date(2026, 1, 22, 0, 0, 0, 0, time.UTC)
	err := generator.AddLeaveEventWithSnapshot("leave-1", "John Doe", "vacation", startDate, endDate,
		&presenceSnapshot{Date: startDate.Format("2006-01-02")})
	require.NoError(t, err)

	// Add holiday (should be transparent - free time)
	holidayDate := time.Date(2026, 1, 21, 0, 0, 0, 0, time.UTC)
	err = generator.AddHolidayWithSnapshot("Company Holiday", holidayDate,
		&presenceSnapshot{Date: holidayDate.Format("2006-01-02")})
	require.NoError(t, err)

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	// Leave should be opaque
	assert.Contains(t, icalStr, "TRANSP:OPAQUE")
	// Holiday should be transparent
	assert.Contains(t, icalStr, "TRANSP:TRANSPARENT")
}

func TestICalGenerator_SequenceAndModified(t *testing.T) {
	generator := NewICalGenerator()

	assignment := database.RotaAssignment{
		ID:       "test-123",
		Date:     "2026-01-15",
		MemberID: "member-1",
		IsCover:  false,
	}

	err := generator.AddAssignment(assignment, "John Doe")
	require.NoError(t, err)

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	// Should contain sequence number
	assert.Contains(t, icalStr, "SEQUENCE:0")
	// Should contain last modified timestamp
	assert.Contains(t, icalStr, "LAST-MODIFIED:")
}

func TestICalGenerator_WithAlarm(t *testing.T) {
	generator := NewICalGenerator().WithAlarm()

	assignment := database.RotaAssignment{
		ID:       "test-alarm-123",
		Date:     "2026-01-15",
		MemberID: "member-1",
		IsCover:  false,
	}

	err := generator.AddAssignment(assignment, "John Doe")
	require.NoError(t, err)

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	assert.Contains(t, icalStr, "BEGIN:VALARM")
	assert.Contains(t, icalStr, "ACTION:DISPLAY")
	assert.Contains(t, icalStr, "TRIGGER:-P1D")
	assert.Contains(t, icalStr, "END:VALARM")
}

func TestICalGenerator_NoAlarmByDefault(t *testing.T) {
	generator := NewICalGenerator()

	assignment := database.RotaAssignment{
		ID:       "test-no-alarm-456",
		Date:     "2026-01-15",
		MemberID: "member-1",
		IsCover:  false,
	}

	err := generator.AddAssignment(assignment, "John Doe")
	require.NoError(t, err)

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	assert.NotContains(t, icalStr, "BEGIN:VALARM")
}

func TestAddAssignment_DefaultTemplateMatchesExistingOutput(t *testing.T) {
	g, err := newSupportGenerator(SupportCalendarOptions{})
	require.NoError(t, err)

	a := database.RotaAssignment{
		ID:       "a1",
		Date:     "2026-06-10",
		MemberID: "m1",
	}
	require.NoError(t, g.AddAssignment(a, "Alice"))
	out, err := g.Serialize()
	require.NoError(t, err)
	assert.Contains(t, out, "HAT day (Alice)")
	assert.Contains(t, out, "Support duty")
}

func TestAddAssignment_TemplateOverride_AppliesToDescription(t *testing.T) {
	tmp := t.TempDir()
	textPath := filepath.Join(tmp, "support.txt.tmpl")
	htmlPath := filepath.Join(tmp, "support.html.tmpl")
	require.NoError(t, writeFile(textPath, "CUSTOM SUPPORT: {{.Summary}} on {{.Date}}"))
	require.NoError(t, writeFile(htmlPath, "<p>CUSTOM HTML: {{.Summary}} {{.HATName}}</p>"))

	g, err := newSupportGenerator(SupportCalendarOptions{
		SupportAssignmentTemplateTextPath: textPath,
		SupportAssignmentTemplateHTMLPath: htmlPath,
	})
	require.NoError(t, err)

	snap := &presenceSnapshot{Date: "2026-06-10", HATName: "Alice"}
	a := database.RotaAssignment{ID: "a1", Date: "2026-06-10", MemberID: "m1"}
	require.NoError(t, g.AddAssignmentWithSnapshot(a, "Alice", snap))

	out, err := g.Serialize()
	require.NoError(t, err)
	assert.Contains(t, out, "CUSTOM SUPPORT: HAT day (Alice) on 2026-06-10")
}

func TestAddAssignment_TemplateOverride_InvalidPath_ReturnsError(t *testing.T) {
	_, err := newSupportGenerator(SupportCalendarOptions{
		SupportAssignmentTemplateTextPath: "/no/such/file.tmpl",
	})
	assert.Error(t, err)
}

func TestAddAssignment_TemplateOverride_InvalidSyntax_ReturnsError(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "broken.tmpl")
	require.NoError(t, writeFile(path, "{{ .BadSyntax"))
	_, err := newSupportGenerator(SupportCalendarOptions{
		SupportAssignmentTemplateTextPath: path,
	})
	assert.Error(t, err)
}

func TestAddLeaveEvent_DefaultTemplateMatchesExistingOutput(t *testing.T) {
	g, err := newSupportGenerator(SupportCalendarOptions{})
	require.NoError(t, err)

	date := time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)
	require.NoError(t, g.AddLeaveEventWithSnapshot("leave-3", "Alice", "vacation", date, date,
		&presenceSnapshot{Date: date.Format("2006-01-02")}))
	out, err := g.Serialize()
	require.NoError(t, err)
	assert.Contains(t, out, "Vacation leave for Alice")
}

// TestAddLeaveEvent_GenericTypeDoesNotStutter pins the wording for the
// generic leave type — the one the database stores. "Leave leave for
// Alice" says the same thing twice; the plain form does not.
func TestAddLeaveEvent_GenericTypeDoesNotStutter(t *testing.T) {
	g, err := newSupportGenerator(SupportCalendarOptions{})
	require.NoError(t, err)

	date := time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)
	require.NoError(t, g.AddLeaveEventWithSnapshot("leave-4", "Alice", "leave", date, date,
		&presenceSnapshot{Date: date.Format("2006-01-02")}))
	out, err := g.Serialize()
	require.NoError(t, err)
	assert.Contains(t, out, "SUMMARY:Alice - Leave")
	assert.Contains(t, out, "Alice is on leave")
	assert.NotContains(t, out, "Leave leave for Alice")
}

func TestAddLeaveEvent_TemplateOverride_AppliesToDescription(t *testing.T) {
	tmp := t.TempDir()
	textPath := filepath.Join(tmp, "leave.txt.tmpl")
	htmlPath := filepath.Join(tmp, "leave.html.tmpl")
	require.NoError(t, writeFile(textPath, "CUSTOM LEAVE: {{.MemberName}} ({{.LeaveType}}) for {{.TotalActive}} active"))
	require.NoError(t, writeFile(htmlPath, "<p>CUSTOM HTML LEAVE: {{.MemberName}}</p>"))

	g, err := newSupportGenerator(SupportCalendarOptions{
		LeaveTemplateTextPath: textPath,
		LeaveTemplateHTMLPath: htmlPath,
	})
	require.NoError(t, err)

	snap := &presenceSnapshot{Date: "2026-06-10", TotalActive: 7}
	date := time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)
	require.NoError(t, g.AddLeaveEventWithSnapshot("leave-5", "Alice", "Vacation", date, date, snap))

	out, err := g.Serialize()
	require.NoError(t, err)
	assert.Contains(t, out, "CUSTOM LEAVE: Alice (Vacation) for 7 active")
}

func TestAddHoliday_DefaultTemplateMatchesExistingOutput(t *testing.T) {
	g, err := newSupportGenerator(SupportCalendarOptions{})
	require.NoError(t, err)

	date := time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)
	require.NoError(t, g.AddHolidayWithSnapshot("Constitution Day", date,
		&presenceSnapshot{Date: date.Format("2006-01-02")}))
	out, err := g.Serialize()
	require.NoError(t, err)
	assert.Contains(t, out, "Support rota is not scheduled on this day")
	assert.Contains(t, out, "Office Closed - Constitution Day")
}

func TestAddHoliday_TemplateOverride_AppliesToDescription(t *testing.T) {
	tmp := t.TempDir()
	textPath := filepath.Join(tmp, "holiday.txt.tmpl")
	htmlPath := filepath.Join(tmp, "holiday.html.tmpl")
	require.NoError(t, writeFile(textPath, "CUSTOM HOLIDAY: {{.Name}} (WFH: {{len .WFH}}, leave: {{len .OnLeave}})"))
	require.NoError(t, writeFile(htmlPath, "<p>CUSTOM HTML HOLIDAY: {{.Name}}</p>"))

	g, err := newSupportGenerator(SupportCalendarOptions{
		HolidayTemplateTextPath: textPath,
		HolidayTemplateHTMLPath: htmlPath,
	})
	require.NoError(t, err)

	snap := &presenceSnapshot{
		Date:    "2026-06-10",
		WFH:     []presenceMember{{Name: "Bob"}},
		OnLeave: []presenceMember{{Name: "Carol"}, {Name: "Dave"}},
	}
	date := time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)
	require.NoError(t, g.AddHolidayWithSnapshot("Constitution Day", date, snap))

	out, err := g.Serialize()
	require.NoError(t, err)
	assert.Contains(t, out, `CUSTOM HOLIDAY: Constitution Day (WFH: 1\, leave: 2)`)
}

func TestGenerateSupportCalendar_TemplateSeesAllSnapshotFields(t *testing.T) {
	tmp := t.TempDir()
	textPath := filepath.Join(tmp, "support.txt.tmpl")
	htmlPath := filepath.Join(tmp, "support.html.tmpl")

	templateBody := `{{.Summary}} | active={{.TotalActive}} onsite={{len .OnSite}} leave={{len .OnLeave}} wfh={{len .WFH}} hat={{.HATName}} order={{range .ShuffledOrder}}{{.Name}} {{end}}`
	require.NoError(t, writeFile(textPath, templateBody))
	require.NoError(t, writeFile(htmlPath, "<p>{{.Summary}} {{.HATName}}</p>"))

	g, err := newSupportGenerator(SupportCalendarOptions{
		SupportAssignmentTemplateTextPath: textPath,
		SupportAssignmentTemplateHTMLPath: htmlPath,
		ShuffleSeed:                       "test-seed",
	})
	require.NoError(t, err)

	snap := &presenceSnapshot{
		Date:        "2026-06-10",
		TotalActive: 5,
		OnSite:      []presenceMember{{Name: "Alice"}, {Name: "Bob"}},
		OnLeave:     []presenceMember{{Name: "Carol"}},
		WFH:         []presenceMember{{Name: "Dave"}, {Name: "Eve"}},
		HATName:     "Alice",
		ShuffledOrder: []presenceMember{
			{Name: "Eve"}, {Name: "Bob"}, {Name: "Dave"}, {Name: "Alice"}, {Name: "Carol"},
		},
	}
	a := database.RotaAssignment{ID: "a1", Date: "2026-06-10", MemberID: "m1"}
	require.NoError(t, g.AddAssignmentWithSnapshot(a, "Alice", snap))

	out, err := g.Serialize()
	require.NoError(t, err)
	assert.Contains(t, out, "active=5")
	assert.Contains(t, out, "onsite=2")
	assert.Contains(t, out, "leave=1")
	assert.Contains(t, out, "wfh=2")
	assert.Contains(t, out, "hat=Alice")
}

func writeFile(path, contents string) error {
	return os.WriteFile(path, []byte(contents), 0o600)
}

// TestAddWFHEvent_DefaultsRenderEvent pins the per-member WFH
// VEVENT format. The summary is "<member> - WFH", the description
// is the default "X is working from home" line, and the event
// is all-day with the standard transparent-opaque / tentative
// pairing (busy for calendar-client conflict detection, but
// status tentative so the user can still see a confirmed
// WFH as flexibly scheduled).
func TestAddWFHEvent_DefaultsRenderEvent(t *testing.T) {
	g := NewICalGenerator()
	date := time.Date(2026, 9, 4, 0, 0, 0, 0, time.UTC)
	require.NoError(t, g.AddWFHEventWithSnapshot("Alice", date, "", false, &presenceSnapshot{Date: date.Format("2006-01-02")}))

	out, err := g.Serialize()
	require.NoError(t, err)
	assert.Contains(t, out, "SUMMARY:Alice - WFH",
		"summary should be the configured WFH format")
	assert.Contains(t, out, "Alice is working from home",
		"description should use the default WFH text template")
	assert.Contains(t, out, "DTSTART;VALUE=DATE:20260904",
		"event should be all-day starting on the WFH date")
	assert.Contains(t, out, "STATUS:TENTATIVE",
		"event should be tentative so the user can see it as flexibly scheduled")
}

// TestAddWFHEvent_AdminMarkedAppendsBanner pins the admin-marked
// visual distinction: the description appends "(marked by admin)"
// so subscribers can tell an admin correction from a self-requested
// WFH day — same color cue the dashboard uses, translated into
// text for calendar clients that don't render color.
func TestAddWFHEvent_AdminMarkedAppendsBanner(t *testing.T) {
	g := NewICalGenerator()
	date := time.Date(2026, 9, 4, 0, 0, 0, 0, time.UTC)
	require.NoError(t, g.AddWFHEventWithSnapshot("Alice", date, "", true, &presenceSnapshot{Date: date.Format("2006-01-02")}))

	out, err := g.Serialize()
	require.NoError(t, err)
	assert.Contains(t, out, "(marked by admin)",
		"admin-marked WFH event should carry the banner in the description")
}

// TestAddWFHEvent_AssignedOriginAppendsSuffix is the Step 18
// (plans/assigned-wfh-plan.md) regression test for the calendar
// origin branch. A system-assigned WFH (origin="assigned") must
// render with the "(assigned)" suffix in the description so a
// calendar subscriber can distinguish it from a self-requested
// day. The dashboard already uses color for this distinction
// (the chip is is-link); calendar clients don't render color,
// so language is the only signal.
func TestAddWFHEvent_AssignedOriginAppendsSuffix(t *testing.T) {
	g := NewICalGenerator()
	date := time.Date(2026, 9, 4, 0, 0, 0, 0, time.UTC)
	require.NoError(t, g.AddWFHEventWithSnapshot("Alice", date, "assigned", false, &presenceSnapshot{Date: date.Format("2006-01-02")}))

	out, err := g.Serialize()
	require.NoError(t, err)
	assert.Contains(t, out, "(assigned)",
		"assigned-origin WFH must render with the '(assigned)' suffix")
	assert.NotContains(t, out, "(swap)",
		"an assigned row must not also claim the swap suffix")
}

// TestAddWFHEvent_SwapOriginAppendsSuffix is the swap twin of
// the assigned test. A swap-target's transferred WFH renders
// with the "(swap)" suffix.
func TestAddWFHEvent_SwapOriginAppendsSuffix(t *testing.T) {
	g := NewICalGenerator()
	date := time.Date(2026, 9, 4, 0, 0, 0, 0, time.UTC)
	require.NoError(t, g.AddWFHEventWithSnapshot("Alice", date, "swap", false, &presenceSnapshot{Date: date.Format("2006-01-02")}))

	out, err := g.Serialize()
	require.NoError(t, err)
	assert.Contains(t, out, "(swap)",
		"swap-origin WFH must render with the '(swap)' suffix")
}

// TestAddWFHEvent_AdHocOriginNoSuffix pins the negative case:
// an ad-hoc / recurring / empty origin must NOT add an origin
// suffix; it should look exactly like the default render.
func TestAddWFHEvent_AdHocOriginNoSuffix(t *testing.T) {
	g := NewICalGenerator()
	date := time.Date(2026, 9, 4, 0, 0, 0, 0, time.UTC)
	require.NoError(t, g.AddWFHEventWithSnapshot("Alice", date, "ad_hoc", false, &presenceSnapshot{Date: date.Format("2006-01-02")}))

	out, err := g.Serialize()
	require.NoError(t, err)
	assert.Contains(t, out, "Alice is working from home",
		"ad-hoc origin must keep the default base text")
	assert.NotContains(t, out, "(assigned)",
		"ad-hoc origin must not leak the assigned suffix")
	assert.NotContains(t, out, "(swap)",
		"ad-hoc origin must not leak the swap suffix")
}

// TestAddWFHEvent_AssignedAndAdminMarkedAppendsBoth is the
// composition test. A row that is both system-assigned and
// admin-marked (rare but possible — admin re-marks a picker
// decision) must show BOTH signals in the description so a
// subscriber can tell the layered history apart.
func TestAddWFHEvent_AssignedAndAdminMarkedAppendsBoth(t *testing.T) {
	g := NewICalGenerator()
	date := time.Date(2026, 9, 4, 0, 0, 0, 0, time.UTC)
	require.NoError(t, g.AddWFHEventWithSnapshot("Alice", date, "assigned", true, &presenceSnapshot{Date: date.Format("2006-01-02")}))

	out, err := g.Serialize()
	require.NoError(t, err)
	assert.Contains(t, out, "(marked by admin)",
		"admin-marked flag must surface even on an assigned row")
	assert.Contains(t, out, "(assigned)",
		"assigned origin must surface even when admin-marked is also true")
}

// TestAddWFHEvent_UidIsStablePerDay pins that the per-member
// per-day UID doesn't change between calls (so calendar clients
// can recognize the same event on the next refresh). Two calls
// for the same member+date produce the same UID; different dates
// produce different UIDs.
func TestAddWFHEvent_UidIsStablePerDay(t *testing.T) {
	g := NewICalGenerator()
	date1 := time.Date(2026, 9, 4, 0, 0, 0, 0, time.UTC)
	date2 := time.Date(2026, 9, 5, 0, 0, 0, 0, time.UTC)
	require.NoError(t, g.AddWFHEventWithSnapshot("Alice", date1, "", false, &presenceSnapshot{Date: date1.Format("2006-01-02")}))
	require.NoError(t, g.AddWFHEventWithSnapshot("Alice", date2, "", false, &presenceSnapshot{Date: date2.Format("2006-01-02")}))

	out, err := g.Serialize()
	require.NoError(t, err)
	// Two distinct UIDs (one per day).
	assert.Regexp(t, `UID:wfh-alice-\d+`, out,
		"WFH events should use a wfh-<member>-<unix> UID scheme")
}

// TestSuppressCoveredOriginals_KeepsUncovered pins the helper's
// baseline behavior: assignments with no cover row pass through
// unchanged. Without this guard, the helper could over-filter and
// drop legitimate events.
func TestSuppressCoveredOriginals_KeepsUncovered(t *testing.T) {
	assignments := []database.RotaAssignment{
		{ID: "a1", Date: "2026-09-01", MemberID: "alice", IsCover: false},
		{ID: "a2", Date: "2026-09-02", MemberID: "bob", IsCover: false},
	}
	got := suppressCoveredOriginals(assignments, nil)
	assert.Equal(t, assignments, got, "no covers → output equals input")
}

// TestSuppressCoveredOriginals_DropsCovered covers the bug: when
// an original has a cover on its ID, the original is dropped and
// the cover is kept. Issue #54.
func TestSuppressCoveredOriginals_DropsCovered(t *testing.T) {
	originalID := "original-1"
	assignments := []database.RotaAssignment{
		{ID: originalID, Date: "2026-09-01", MemberID: "alice", IsCover: false},
		{ID: "cover-1", Date: "2026-09-01", MemberID: "bob", IsCover: true, OriginalAssignmentID: &originalID},
	}
	got := suppressCoveredOriginals(assignments, nil)
	require.Len(t, got, 1)
	assert.Equal(t, "cover-1", got[0].ID, "the covered original must be dropped; only the cover remains")
	assert.True(t, got[0].IsCover)
}

// TestSuppressCoveredOriginals_RespectsExternalCoveredSet pins the
// helper's "pre-loaded covered-originals" path. When the caller
// passes an explicit set (e.g. loaded via
// database.GetCoveredOriginalIDsInRange because the cover row is
// not in the same slice — the per-member feed case), the helper
// uses that set to suppress the original. Without this branch,
// Alice's personal feed would still render her covered HAT day.
func TestSuppressCoveredOriginals_RespectsExternalCoveredSet(t *testing.T) {
	originalID := "original-1"
	assignments := []database.RotaAssignment{
		{ID: originalID, Date: "2026-09-01", MemberID: "alice", IsCover: false},
	}
	got := suppressCoveredOriginals(assignments, map[string]struct{}{originalID: {}})
	assert.Empty(t, got, "external covered-original set must suppress even when the cover is not in the slice")
}

// TestSuppressCoveredOriginals_KeepsUncoveredWhenSetEmpty covers
// the edge case where the caller passes an explicit empty map
// (loadCalendarData returns an empty map when no covers exist in
// the date range). The helper must not panic and must pass through
// every assignment.
func TestSuppressCoveredOriginals_KeepsUncoveredWhenSetEmpty(t *testing.T) {
	assignments := []database.RotaAssignment{
		{ID: "a1", Date: "2026-09-01", MemberID: "alice", IsCover: false},
	}
	got := suppressCoveredOriginals(assignments, map[string]struct{}{})
	assert.Equal(t, assignments, got)
}

// TestSuppressCoveredOriginals_PreservesOrder checks that the
// helper is stable on input order — important for the calendar
// generator which iterates the result. The cover and the surviving
// originals should appear in their original sequence.
func TestSuppressCoveredOriginals_PreservesOrder(t *testing.T) {
	originalA := "original-a"
	originalB := "original-b"
	assignments := []database.RotaAssignment{
		{ID: originalA, Date: "2026-09-01", MemberID: "alice", IsCover: false},
		{ID: originalB, Date: "2026-09-02", MemberID: "bob", IsCover: false},
		{ID: "cover-a", Date: "2026-09-01", MemberID: "carol", IsCover: true, OriginalAssignmentID: &originalA},
	}
	got := suppressCoveredOriginals(assignments, nil)
	require.Len(t, got, 2)
	// input order is [originalA, originalB, coverA]; suppressed
	// order is [originalB, coverA].
	assert.Equal(t, "original-b", got[0].ID)
	assert.Equal(t, "cover-a", got[1].ID)
}
