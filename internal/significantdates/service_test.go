package significantdates

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupService builds a service over a fresh, migrated database. The
// default lead time is 7 days, the documented default.
func setupService(t *testing.T) (*Service, *database.DB) {
	t.Helper()
	db, err := database.New(t.TempDir() + "/significant_dates_test.db")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return NewService(db, defaultAheadDays), db
}

// mustCreate stores an item and fails the test if it cannot.
func mustCreate(t *testing.T, s *Service, d SignificantDate) SignificantDate {
	t.Helper()
	created, err := s.Create(context.Background(), d, "")
	require.NoError(t, err)
	return created
}

// day parses a YYYY-MM-DD string as a UTC day.
func day(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse("2006-01-02", value)
	require.NoError(t, err)
	return parsed
}

// TestLoadConfigFromEnv pins the operator's default lead: 7 days,
// overridable with SIGNIFICANT_DATES_AHEAD_DAYS.
func TestLoadConfigFromEnv(t *testing.T) {
	t.Setenv("SIGNIFICANT_DATES_AHEAD_DAYS", "")
	assert.Equal(t, 7, LoadConfigFromEnv(), "the documented default is 7 days")

	t.Setenv("SIGNIFICANT_DATES_AHEAD_DAYS", "14")
	assert.Equal(t, 14, LoadConfigFromEnv())

	t.Setenv("SIGNIFICANT_DATES_AHEAD_DAYS", "not-a-number")
	assert.Equal(t, 7, LoadConfigFromEnv(), "a garbage value falls back to the default")
}

// TestVisible_OneShotWindow pins the visibility window of a one-shot
// item: it appears lead_days before it falls due and disappears once
// it has passed.
func TestVisible_OneShotWindow(t *testing.T) {
	ctx := context.Background()
	s, _ := setupService(t)

	mustCreate(t, s, SignificantDate{
		Title:      "Leave deadline for January",
		Date:       "2026-12-20",
		Recurrence: RecurrenceNone,
	})

	// Seven days before: the first day of the 7-day window.
	visible, err := s.Visible(ctx, day(t, "2026-12-13"))
	require.NoError(t, err)
	require.Len(t, visible, 1)
	assert.Equal(t, "2026-12-20", visible[0].Date)

	// A day before the window opens.
	visible, err = s.Visible(ctx, day(t, "2026-12-12"))
	require.NoError(t, err)
	assert.Empty(t, visible, "the item must not be visible before its lead window opens")

	// The first day of the window.
	visible, err = s.Visible(ctx, day(t, "2026-12-14"))
	require.NoError(t, err)
	require.Len(t, visible, 1)
	assert.Equal(t, "2026-12-20", visible[0].Date)
	assert.Equal(t, "Leave deadline for January", visible[0].Title)

	// On the day itself it is still visible.
	visible, err = s.Visible(ctx, day(t, "2026-12-20"))
	require.NoError(t, err)
	require.Len(t, visible, 1)
	assert.Equal(t, "2026-12-20", visible[0].Date)

	// The day after it has passed.
	visible, err = s.Visible(ctx, day(t, "2026-12-21"))
	require.NoError(t, err)
	assert.Empty(t, visible, "the item must disappear once it has passed")
}

// TestVisible_ItemLeadDaysOverridesDefault pins the per-item lead
// time: an item with its own lead_days uses it instead of the
// service default.
func TestVisible_ItemLeadDaysOverridesDefault(t *testing.T) {
	ctx := context.Background()
	s, _ := setupService(t)

	lead := 30
	mustCreate(t, s, SignificantDate{
		Title:      "Office closed for maintenance",
		Date:       "2026-12-20",
		Recurrence: RecurrenceNone,
		LeadDays:   &lead,
	})

	// Inside the item's own 30-day window, outside the 7-day default.
	visible, err := s.Visible(ctx, day(t, "2026-12-01"))
	require.NoError(t, err)
	require.Len(t, visible, 1, "the item's own lead time applies")
	assert.Equal(t, "2026-12-20", visible[0].Date)
}

// TestVisible_YearlyRollsToNextYear pins the yearly series: an item
// dated 15 December recurs on 15 December every year, and once the
// 2026 occurrence has passed the item's current occurrence is the
// 2027 one.
func TestVisible_YearlyRollsToNextYear(t *testing.T) {
	ctx := context.Background()
	s, _ := setupService(t)

	mustCreate(t, s, SignificantDate{
		Title:      "Leave deadline for the January period",
		Date:       "2026-12-15",
		Recurrence: RecurrenceYearly,
	})

	// Before the 2026 occurrence: the 2026 one is the current one.
	visible, err := s.Visible(ctx, day(t, "2026-12-10"))
	require.NoError(t, err)
	require.Len(t, visible, 1)
	assert.Equal(t, "2026-12-15", visible[0].Date)

	// After the 2026 occurrence has passed: the current occurrence is
	// the 2027 one, which is not due soon yet.
	visible, err = s.Visible(ctx, day(t, "2026-12-20"))
	require.NoError(t, err)
	assert.Empty(t, visible, "the next year's occurrence is not due yet")

	// A year later, in the lead window of the 2027 occurrence.
	visible, err = s.Visible(ctx, day(t, "2027-12-09"))
	require.NoError(t, err)
	require.Len(t, visible, 1)
	assert.Equal(t, "2027-12-15", visible[0].Date)
}

// TestVisible_YearlyBeforeLeadWindow pins that a yearly item is
// hidden before its lead window opens.
func TestVisible_YearlyBeforeLeadWindow(t *testing.T) {
	ctx := context.Background()
	s, _ := setupService(t)

	mustCreate(t, s, SignificantDate{
		Title:      "Leave deadline for the January period",
		Date:       "2026-12-15",
		Recurrence: RecurrenceYearly,
	})

	visible, err := s.Visible(ctx, day(t, "2026-12-01"))
	require.NoError(t, err)
	assert.Empty(t, visible, "the lead window has not opened yet")
}

// TestVisible_YearlyLeapDay pins that a yearly item on 29 February
// skips the years that have no 29 February.
func TestVisible_YearlyLeapDay(t *testing.T) {
	ctx := context.Background()
	s, _ := setupService(t)

	mustCreate(t, s, SignificantDate{
		Title:      "Leap day",
		Date:       "2028-02-29",
		Recurrence: RecurrenceYearly,
	})

	// 2027 is not a leap year, so the occurrence is the 2028 one.
	visible, err := s.Visible(ctx, day(t, "2028-02-23"))
	require.NoError(t, err)
	require.Len(t, visible, 1)
	assert.Equal(t, "2028-02-29", visible[0].Date, "the non-leap years are skipped")

	// A year before the first occurrence there is none at all.
	visible, err = s.Visible(ctx, day(t, "2027-02-23"))
	require.NoError(t, err)
	assert.Empty(t, visible)
}

// TestVisible_BoundaryIsExact pins the exact edges of the window:
// the item is visible on the day occurrence − lead, hidden the day
// before, and stays visible through the end of its due day.
func TestVisible_BoundaryIsExact(t *testing.T) {
	ctx := context.Background()
	s, _ := setupService(t)

	mustCreate(t, s, SignificantDate{
		Title:      "Deadline",
		Date:       "2026-12-20",
		Recurrence: RecurrenceNone,
	})

	visible, err := s.Visible(ctx, day(t, "2026-12-12"))
	require.NoError(t, err)
	assert.Empty(t, visible, "the day before the window opens nothing shows")

	visible, err = s.Visible(ctx, day(t, "2026-12-13"))
	require.NoError(t, err)
	assert.Len(t, visible, 1, "the window opens exactly on occurrence − lead")

	visible, err = s.Visible(ctx, day(t, "2026-12-20"))
	require.NoError(t, err)
	assert.Len(t, visible, 1, "the item stays visible through the end of its due day")
}

// TestVisible_OrdersSoonestFirst pins the order the pages render the
// items in.
func TestVisible_OrdersSoonestFirst(t *testing.T) {
	ctx := context.Background()
	s, _ := setupService(t)

	mustCreate(t, s, SignificantDate{Title: "Later", Date: "2026-12-20", Recurrence: RecurrenceNone})
	mustCreate(t, s, SignificantDate{Title: "Sooner", Date: "2026-12-16", Recurrence: RecurrenceNone})

	visible, err := s.Visible(ctx, day(t, "2026-12-15"))
	require.NoError(t, err)
	require.Len(t, visible, 2)
	assert.Equal(t, "Sooner", visible[0].Title)
	assert.Equal(t, "Later", visible[1].Title)
}

// TestOccurrencesInRange_ReturnsEveryOccurrence pins the feed's
// question: every occurrence inside the range, lead window or not.
func TestOccurrencesInRange_ReturnsEveryOccurrence(t *testing.T) {
	ctx := context.Background()
	s, _ := setupService(t)

	mustCreate(t, s, SignificantDate{Title: "Inside", Date: "2026-12-20", Recurrence: RecurrenceNone})
	mustCreate(t, s, SignificantDate{Title: "Outside", Date: "2027-06-01", Recurrence: RecurrenceNone})

	occurrences, err := s.OccurrencesInRange(ctx,
		day(t, "2026-12-01"), day(t, "2026-12-31"))
	require.NoError(t, err)
	require.Len(t, occurrences, 1)
	assert.Equal(t, "Inside", occurrences[0].Title)
	assert.Equal(t, "2026-12-20", occurrences[0].Date)
}

// TestOccurrencesInRange_YearlyInNextYear pins that a yearly item
// turns up in next year's window without being edited.
func TestOccurrencesInRange_YearlyInNextYear(t *testing.T) {
	ctx := context.Background()
	s, _ := setupService(t)

	mustCreate(t, s, SignificantDate{
		Title:      "Leave deadline for the January period",
		Date:       "2026-12-15",
		Recurrence: RecurrenceYearly,
	})

	occurrences, err := s.OccurrencesInRange(ctx,
		day(t, "2026-12-01"), day(t, "2026-12-31"))
	require.NoError(t, err)
	require.Len(t, occurrences, 1)
	assert.Equal(t, "2026-12-15", occurrences[0].Date)

	occurrences, err = s.OccurrencesInRange(ctx,
		day(t, "2027-12-01"), day(t, "2027-12-31"))
	require.NoError(t, err)
	require.Len(t, occurrences, 1)
	assert.Equal(t, "2027-12-15", occurrences[0].Date, "the yearly item recurs next year")
}

// TestList_ReturnsEveryItem pins that the admin page sees the items
// whose date has passed too.
func TestList_ReturnsEveryItem(t *testing.T) {
	ctx := context.Background()
	s, _ := setupService(t)

	mustCreate(t, s, SignificantDate{Title: "Past", Date: "2020-01-01", Recurrence: RecurrenceNone})
	mustCreate(t, s, SignificantDate{Title: "Future", Date: "2030-01-01", Recurrence: RecurrenceNone})

	items, err := s.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 2)
}

// TestCreate_RecordsTheActor pins that the creator is the admin who
// made the item, not anything the form sent.
func TestCreate_RecordsTheActor(t *testing.T) {
	ctx := context.Background()
	s, db := setupService(t)

	actor := "user-1"
	_, err := db.ExecContext(ctx,
		`INSERT INTO users (id, email, name, provider, provider_id) VALUES (?, ?, ?, ?, ?)`,
		actor, "admin@example.com", "Admin", "test", "test-1")
	require.NoError(t, err)

	created, err := s.Create(ctx, SignificantDate{
		Title:      "Deadline",
		Date:       "2026-12-20",
		Recurrence: RecurrenceNone,
	}, actor)
	require.NoError(t, err)
	require.NotNil(t, created.CreatedBy)
	assert.Equal(t, actor, *created.CreatedBy)

	items, err := s.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.NotNil(t, items[0].CreatedBy)
	assert.Equal(t, actor, *items[0].CreatedBy)
}

// TestUpdateAndDelete pins the edit and remove paths.
func TestUpdateAndDelete(t *testing.T) {
	ctx := context.Background()
	s, _ := setupService(t)

	created := mustCreate(t, s, SignificantDate{
		Title:      "Old title",
		Date:       "2026-12-20",
		Recurrence: RecurrenceNone,
	})

	lead := 3
	created.Title = "New title"
	created.Date = "2026-12-21"
	created.Recurrence = RecurrenceYearly
	created.LeadDays = &lead
	require.NoError(t, s.Update(ctx, created, ""))

	items, err := s.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "New title", items[0].Title)
	assert.Equal(t, "2026-12-21", items[0].Date)
	assert.Equal(t, RecurrenceYearly, items[0].Recurrence)
	require.NotNil(t, items[0].LeadDays)
	assert.Equal(t, 3, *items[0].LeadDays)

	require.NoError(t, s.Delete(ctx, created.ID))
	items, err = s.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, items)
}
