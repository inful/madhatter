package calendar

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newCalendarTestDB(t *testing.T) *database.DB {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	t.Setenv("MIGRATIONS_PATH", filepath.Join(repoRoot, "migrations"))
	db, err := database.New(filepath.Join(t.TempDir(), "test.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// stubHolidayLookup records whether a given date is a holiday.
type stubHolidayLookup struct {
	holidays map[string]string
}

func (s *stubHolidayLookup) GetHoliday(dateStr string) (string, bool) {
	if s.holidays == nil {
		return "", false
	}
	name, ok := s.holidays[dateStr]
	return name, ok
}

func TestComputePresenceSnapshot_EmptyDB(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	b := newPresenceBuilder(db, nil, "seed")
	snap, err := b.SnapshotFor(ctx, "2026-06-10")
	require.NoError(t, err)

	assert.Equal(t, "2026-06-10", snap.Date)
	assert.False(t, snap.IsWeekend)
	assert.False(t, snap.IsHoliday)
	assert.Equal(t, 0, snap.TotalActive)
	assert.Empty(t, snap.OnSite)
	assert.Empty(t, snap.OnLeave)
	assert.Empty(t, snap.WFH)
	assert.Empty(t, snap.HATName)
}

func TestComputePresenceSnapshot_TwoOnLeaveThreeOnSite(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Dave", "dave@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Eve", "eve@example.com", nil)
	require.NoError(t, err)

	// Alice and Bob on leave today.
	_, err = db.CreateLeaveRecord(ctx, aliceID, "2026-06-10", "2026-06-10", database.LeaveTypeLeave)
	require.NoError(t, err)
	_, err = db.CreateLeaveRecord(ctx, bobID, "2026-06-10", "2026-06-10", database.LeaveTypeLeave)
	require.NoError(t, err)

	b := newPresenceBuilder(db, nil, "seed")
	snap, err := b.SnapshotFor(ctx, "2026-06-10")
	require.NoError(t, err)

	assert.Equal(t, 5, snap.TotalActive)
	assert.Len(t, snap.OnLeave, 2)
	assert.Empty(t, snap.WFH)
	assert.Len(t, snap.OnSite, 3)
}

func TestComputePresenceSnapshot_WFHIncluded(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// Use a date strictly in the future so the DB doesn't reject it
	// as a past date. The exact date doesn't matter for the snapshot
	// logic being tested.
	wfhDate := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, aliceID, wfhDate, time.Now().UTC()))

	b := newPresenceBuilder(db, nil, "seed")
	snap, err := b.SnapshotFor(ctx, wfhDate)
	require.NoError(t, err)

	assert.Equal(t, 1, snap.TotalActive)
	assert.Len(t, snap.WFH, 1)
	assert.Equal(t, "Alice", snap.WFH[0].Name)
	assert.Empty(t, snap.OnSite)
}

func TestComputePresenceSnapshot_HATNonCover(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.CreateRotaAssignment(ctx, "2026-06-10", aliceID, false, nil)
	require.NoError(t, err)

	b := newPresenceBuilder(db, nil, "seed")
	snap, err := b.SnapshotFor(ctx, "2026-06-10")
	require.NoError(t, err)
	assert.Equal(t, "Alice", snap.HATName)
	assert.False(t, snap.HATIsCover)
	assert.Equal(t, aliceID, snap.HATMemberID)
}

func TestComputePresenceSnapshot_HATCoverOnly(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.CreateRotaAssignment(ctx, "2026-06-10", aliceID, true, nil)
	require.NoError(t, err)

	b := newPresenceBuilder(db, nil, "seed")
	snap, err := b.SnapshotFor(ctx, "2026-06-10")
	require.NoError(t, err)
	assert.Equal(t, "Alice", snap.HATName)
	assert.True(t, snap.HATIsCover)
}

// TestComputePresenceSnapshot_UncoveredWhenNoCover asserts the
// snapshot flags a day the rota leaves uncovered: the named member is
// on leave and no cover was found. Without the flag the calendar
// would present the absent member as on duty.
func TestComputePresenceSnapshot_UncoveredWhenNoCover(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// The rota names Alice, who is on leave, and no cover was found.
	_, err = db.CreateRotaAssignment(ctx, "2026-06-10", aliceID, false, nil)
	require.NoError(t, err)
	_, err = db.CreateLeaveRecord(ctx, aliceID, "2026-06-10", "2026-06-10", database.LeaveTypeLeave)
	require.NoError(t, err)

	b := newPresenceBuilder(db, nil, "seed")
	snap, err := b.SnapshotFor(ctx, "2026-06-10")
	require.NoError(t, err)

	assert.True(t, snap.HATUncovered, "nobody is covering the day")
	assert.Equal(t, aliceID, snap.HATMemberID)
}

func TestComputePresenceSnapshot_StableOrderSameSeed(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)
	for _, name := range []string{"Alice", "Bob", "Carol", "Dave"} {
		_, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
	}

	b1 := newPresenceBuilder(db, nil, "salt")
	s1, err := b1.SnapshotFor(ctx, "2026-06-10")
	require.NoError(t, err)
	b2 := newPresenceBuilder(db, nil, "salt")
	s2, err := b2.SnapshotFor(ctx, "2026-06-10")
	require.NoError(t, err)

	require.Len(t, s1.ShuffledOrder, 4)
	require.Len(t, s2.ShuffledOrder, 4)
	for i := range s1.ShuffledOrder {
		assert.Equal(t, s1.ShuffledOrder[i].Name, s2.ShuffledOrder[i].Name, "position %d", i)
	}
}

func TestComputePresenceSnapshot_DifferentSeedDifferentOrder(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)
	for _, name := range []string{"Alice", "Bob", "Carol", "Dave", "Eve", "Frank"} {
		_, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
	}

	b1 := newPresenceBuilder(db, nil, "salt-1")
	s1, err := b1.SnapshotFor(ctx, "2026-06-10")
	require.NoError(t, err)
	b2 := newPresenceBuilder(db, nil, "salt-2")
	s2, err := b2.SnapshotFor(ctx, "2026-06-10")
	require.NoError(t, err)

	// With six members and two distinct salts, the chance of identical
	// orderings is 1/720, so a mismatch is essentially guaranteed.
	require.Len(t, s1.ShuffledOrder, 6)
	require.Len(t, s2.ShuffledOrder, 6)
	matches := 0
	for i := range s1.ShuffledOrder {
		if s1.ShuffledOrder[i].Name == s2.ShuffledOrder[i].Name {
			matches++
		}
	}
	assert.Less(t, matches, 6, "expected different seeds to produce different orderings")
}

func TestComputePresenceSnapshot_NilMaterialiserOK(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)
	b := newPresenceBuilder(db, nil, "seed")
	_, err := b.SnapshotFor(ctx, "2026-06-10")
	require.NoError(t, err)
}

// TestPresenceBuilder_ReadsTheRosterOnce pins the roster read to one
// per feed request.
//
// The snapshot is built once per day of the feed's window — 90 days
// for a member feed, the whole horizon for the team feed — and every
// one of those days read the same team. The team does not change
// mid-request, so the roster is read once and reused for every day.
//
// The query count is not observable from inside this package (the
// database package exposes no query counter), so the test pins the
// consequence instead: the roster the second day sees is the roster
// the first day saw.
func TestPresenceBuilder_ReadsTheRosterOnce(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	b := newPresenceBuilder(db, nil, "seed")

	first, err := b.SnapshotFor(ctx, "2026-06-10")
	require.NoError(t, err)
	require.Len(t, first.OnSite, 1)
	require.Equal(t, "Alice", first.OnSite[0].Name)

	// The roster changes under the builder.
	require.NoError(t, db.UpdateTeamMember(ctx, aliceID, "Zoe", "alice@example.com", nil))

	second, err := b.SnapshotFor(ctx, "2026-06-11")
	require.NoError(t, err)
	require.Len(t, second.OnSite, 1)
	assert.Equal(t, "Alice", second.OnSite[0].Name,
		"the roster must be read once per feed request, not once per day")
}

// TestPresenceBuilder_TheHATComesFromThePreloadedAssignments pins
// that the day's HAT is read from the window's assignments.
//
// The builder used to ask the database for the day's assignments for
// every day of the feed's window: a member feed over ninety days ran
// ninety queries for the HAT alone. The window is read once now.
func TestPresenceBuilder_TheHATComesFromThePreloadedAssignments(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	date := "2026-06-10"
	origAssignmentID, err := db.CreateRotaAssignment(ctx, date, aliceID, false, nil)
	require.NoError(t, err)
	_, err = db.CreateRotaAssignment(ctx, date, bobID, true, &origAssignmentID)
	require.NoError(t, err)

	b := newPresenceBuilder(db, nil, "seed")
	snap, err := b.SnapshotFor(ctx, date)
	require.NoError(t, err)
	assert.Equal(t, "Bob", snap.HATName, "the cover holds the day")
	assert.True(t, snap.HATIsCover)

	// The window was read once, and both of the day's assignments are
	// in it.
	assert.Len(t, b.assignmentsByDate[date], 2,
		"the window's assignments are read once, not once per day")
}

// TestPresenceBuilder_ADayOutsideThePreloadedWindowStillFindsItsHAT
// pins the fallback: a day the preload does not cover is still
// answered, by the single-day query.
func TestPresenceBuilder_ADayOutsideThePreloadedWindowStillFindsItsHAT(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// Further back than the preload window reaches.
	date := time.Now().UTC().AddDate(0, 0, -(presencePreloadDaysBehind + 30)).Format("2006-01-02")
	_, err = db.CreateRotaAssignment(ctx, date, aliceID, false, nil)
	require.NoError(t, err)

	b := newPresenceBuilder(db, nil, "seed")
	snap, err := b.SnapshotFor(ctx, date)
	require.NoError(t, err)
	assert.Equal(t, "Alice", snap.HATName,
		"a day outside the preloaded window is still answered")
}

func TestComputePresenceSnapshot_HolidayLookup(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)
	hl := &stubHolidayLookup{holidays: map[string]string{"2026-06-10": "Test Holiday"}}

	b := newPresenceBuilder(db, hl, "seed")
	snap, err := b.SnapshotFor(ctx, "2026-06-10")
	require.NoError(t, err)
	assert.True(t, snap.IsHoliday)
	assert.Equal(t, "Test Holiday", snap.HolidayName)
}

func TestComputePresenceSnapshot_WeekendFlag(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)
	b := newPresenceBuilder(db, nil, "seed")
	// 2026-06-13 is a Saturday.
	snap, err := b.SnapshotFor(ctx, "2026-06-13")
	require.NoError(t, err)
	assert.True(t, snap.IsWeekend)
}

// TestGetHATForDate_PrefersCover verifies the documented precedence:
// when both an original and a cover assignment exist for the date,
// the cover row wins and isCover=true is returned.
func TestGetHATForDate_PrefersCover(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	originalID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	coverID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	date := "2026-07-15"
	origAssignmentID, err := db.CreateRotaAssignment(ctx, date, originalID, false, nil)
	require.NoError(t, err)
	_, err = db.CreateRotaAssignment(ctx, date, coverID, true, &origAssignmentID)
	require.NoError(t, err)

	name, _, isCover, err := getHATForDate(ctx, db, date)
	require.NoError(t, err)
	assert.Equal(t, "Bob", name)
	assert.True(t, isCover)
}

// TestGetHATForDate_OnlyOriginal verifies the no-cover branch.
func TestGetHATForDate_OnlyOriginal(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	date := "2026-07-16"
	_, err = db.CreateRotaAssignment(ctx, date, memberID, false, nil)
	require.NoError(t, err)

	name, _, isCover, err := getHATForDate(ctx, db, date)
	require.NoError(t, err)
	assert.Equal(t, "Alice", name)
	assert.False(t, isCover)
}

// TestGetHATForDate_NoAssignments verifies the empty-result branch.
func TestGetHATForDate_NoAssignments(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	name, _, isCover, err := getHATForDate(ctx, db, "2026-07-17")
	require.NoError(t, err)
	assert.Empty(t, name)
	assert.False(t, isCover)
}

// TestGetHATForDate_InvalidDate verifies the date-parsing error path.
func TestGetHATForDate_InvalidDate(t *testing.T) {
	ctx := context.Background()
	db := newCalendarTestDB(t)

	name, _, isCover, err := getHATForDate(ctx, db, "not-a-date")
	require.Error(t, err)
	assert.Empty(t, name)
	assert.False(t, isCover)
}
