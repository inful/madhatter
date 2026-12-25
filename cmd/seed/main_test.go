package main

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

// setupSeedTestDB creates a temp DB at a unique path and sets
// MIGRATIONS_PATH so database.New finds the migrations directory.
// Mirrors setupBackupTestDB (cmd/backup_test.go).
func setupSeedTestDB(t *testing.T) *database.DB {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	require.True(t, ok)
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(filename), "..", ".."))
	t.Setenv("MIGRATIONS_PATH", filepath.Join(repoRoot, "migrations"))

	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := database.New(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// midnight is today at midnight, in UTC — the same shape of value
// the seeder passes when it runs for real.
func midnight() time.Time {
	now := time.Now().UTC()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

// TestSeed_ProducesAFixtureWorthLookingAt pins the shape of the
// fixture. The interface audit looks at pages with content on them:
// an empty database shows empty states and says nothing about layout.
//
// The dev user is seeded first because the first user to log in
// becomes the administrator, and the fake login resolves
// dev@example.com.
func TestSeed_ProducesAFixtureWorthLookingAt(t *testing.T) {
	db := setupSeedTestDB(t)
	ctx := context.Background()
	today := midnight()

	require.NoError(t, seed(db, today))

	members, err := db.GetAllTeamMembers(ctx)
	require.NoError(t, err)
	assert.Len(t, members, 10)

	// The list comes back in the database's order, not the order the
	// fixture added them in, so the dev user is found by address.
	var dev database.TeamMember
	for _, m := range members {
		if m.Email == "dev@example.com" {
			dev = m
		}
	}
	require.NotEmpty(t, dev.ID, "the fixture must seed dev@example.com, so the fake login resolves it")

	proposals, err := db.GetQueries().ListLeaveProposals(ctx)
	require.NoError(t, err)
	statuses := map[string]bool{}
	for _, p := range proposals {
		statuses[p.Status] = true
	}
	for _, want := range []string{"proposed", "approved", "denied", "cancelled"} {
		assert.True(t, statuses[want], "a %s leave proposal must exist", want)
	}

	rows, err := db.GetWFHRequestsByMember(ctx, dev.ID)
	require.NoError(t, err)
	assert.NotEmpty(t, rows,
		"the dev member must have WFH rows, so the quota card and the on-site picker have something to show")

	assignments, err := db.GetAssignmentsByDateRange(ctx,
		today.Format("2006-01-02"), today.AddDate(0, 0, rotaDays).Format("2006-01-02"))
	require.NoError(t, err)
	assert.NotEmpty(t, assignments, "the matrix must have rows to show")
}

// TestSeed_SucceedsOnAnyWeekday pins that the fixture can be seeded
// on any day of the week, and that it lands on working days.
//
// The WFH days were three independent shifts from today, each moved
// forward to a working day. On a Wednesday two of them landed on the
// same date and the seed died half-way through, leaving a database
// with a team, some leave and one WFH row — and the audit carried on
// against it without noticing.
//
// The next seven days cover every weekday between them, so the loop
// exercises all seven. The dates are in the future because the
// service refuses a WFH day that has already passed, which is the
// one thing the fixture cannot fake.
func TestSeed_SucceedsOnAnyWeekday(t *testing.T) {
	start := midnight()

	for i := range 7 {
		today := start.AddDate(0, 0, i)
		db := setupSeedTestDB(t)
		ctx := context.Background()

		require.NoErrorf(t, seed(db, today), "the fixture must seed on %s", today.Weekday())

		rows, err := db.GetWFHRequestsByMember(ctx, devMemberID(t, db))
		require.NoError(t, err)

		dates := map[string]bool{}
		for _, row := range rows {
			assert.Falsef(t, dates[row.Date],
				"two WFH rows land on %s when seeded on %s", row.Date, today.Weekday())
			dates[row.Date] = true
		}
		assert.Lenf(t, rows, wfhDays,
			"the dev member needs %d WFH rows — a recurring one, an ad-hoc one and a withdrawn one — when seeded on %s",
			wfhDays, today.Weekday())

		assignments, err := db.GetAssignmentsByDateRange(ctx,
			today.Format("2006-01-02"), today.AddDate(0, 0, rotaDays).Format("2006-01-02"))
		require.NoError(t, err)
		assert.NotEmptyf(t, assignments,
			"the rota must land on working days when the fixture starts on %s", today.Weekday())
	}
}

// devMemberID returns the id of the seeded dev user.
func devMemberID(t *testing.T, db *database.DB) string {
	t.Helper()
	members, err := db.GetAllTeamMembers(context.Background())
	require.NoError(t, err)
	for _, m := range members {
		if m.Email == "dev@example.com" {
			return m.ID
		}
	}
	t.Fatal("the fixture must seed dev@example.com")
	return ""
}
