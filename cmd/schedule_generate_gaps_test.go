package cmd

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/rota"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestScheduleGenerate_FillsOnlyTheGaps pins the CLI's generate to the
// path the web and the API use: fill the gaps, and leave the days that
// already have assignments alone.
//
// The CLI used to call the engine's GenerateSchedule, which walks every
// day of the range. On a day that already has a cover, the engine
// computes the cover and records the rotation slot BEFORE the insert is
// skipped on the unique constraint — so the cover rotation advanced for
// days the command did not write, and the CLI filled the same gap with a
// different person than the server did.
func TestScheduleGenerate_FillsOnlyTheGaps(t *testing.T) {
	bin := buildCLI(t)

	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)

	dbPath := rotaWithACover(t, start, end)
	before := rotaByDate(t, dbPath, start, end)
	require.Contains(t, before, "2026-12-01", "the fixture must have a day with a cover")
	require.Contains(t, before["2026-12-01"], "cover")

	// What the server does with the same data: fill the gaps.
	serverPath := copyDBFile(t, dbPath)
	serverDB, err := database.Open(serverPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serverDB.Close() })
	_, err = rota.NewScheduleMaintenance(serverDB).GenerateMissingDays(t.Context(), start, end)
	require.NoError(t, err)
	want := assignmentsByDate(t, serverDB, start, end)

	// The CLI.
	//nolint:gosec // G204: the arguments are literals and the path is a test-owned temp dir.
	cmd := exec.CommandContext(t.Context(), bin, "schedule", "generate",
		start.Format("2006-01-02"), end.Format("2006-01-02"))
	cmd.Env = append(os.Environ(), "DATABASE_PATH="+dbPath)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "the command must succeed; output: %s", out)

	cliDB, err := database.Open(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cliDB.Close() })
	got := assignmentsByDate(t, cliDB, start, end)

	// The day that already had assignments is left alone.
	assert.Equal(t, before["2026-12-01"], got["2026-12-01"],
		"the day that already had a cover must keep it")

	// The gap days are filled.
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		assert.Contains(t, got, d.Format("2006-01-02"), "the gap on %s must be filled", d)
	}

	// And the CLI fills them with the same people the server does.
	assert.Equal(t, want, got,
		"the CLI must fill the same gaps with the same people as the server")
}

// rotaWithACover builds a database whose rota holds one day with a cover
// and leaves the rest of the range empty.
//
// The covers are written by the reassign pass — the path the server's
// startup hook runs — which leaves the persisted cover rotation anchor
// where it was. That is the state a live rota is in: the covers are on
// disk and the rotation anchor is behind them.
func rotaWithACover(t *testing.T, start, end time.Time) string {
	t.Helper()

	_, filename, _, ok := runtime.Caller(0)
	require.True(t, ok)
	t.Setenv("MIGRATIONS_PATH", filepath.Join(
		filepath.Clean(filepath.Join(filepath.Dir(filename), "..")),
		"migrations",
	))

	dbPath := filepath.Join(t.TempDir(), "support_rota.db")
	db, err := database.New(dbPath)
	require.NoError(t, err)

	ctx := context.Background()
	ids := map[string]string{}
	for _, name := range []string{"Alice", "Bob", "Charlie", "Dave", "Erin"} {
		id, addErr := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, addErr)
		ids[name] = id
	}

	// One rostered day, and a leave that needs a cover on it.
	require.NoError(t, rota.NewEngine(db).GenerateSchedule(ctx, start, start))
	_, err = db.CreateLeaveRecord(ctx, ids["Alice"],
		start.Format("2006-01-02"), end.Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)

	_, err = rota.NewScheduleMaintenance(db).ReassignCovers(ctx)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	return dbPath
}

// copyDBFile copies a database file so a second run can work on the same
// data.
func copyDBFile(t *testing.T, src string) string {
	t.Helper()

	//nolint:gosec // G304/G703: the path is a test-owned temp dir, not user input.
	blob, err := os.ReadFile(src)
	require.NoError(t, err)
	dst := filepath.Join(t.TempDir(), "support_rota.db")
	//nolint:gosec // G703: the path is a test-owned temp dir, not user input.
	require.NoError(t, os.WriteFile(dst, blob, 0o600))
	return dst
}

// rotaByDate reads a database file and returns its rota rows per date.
func rotaByDate(t *testing.T, dbPath string, start, end time.Time) map[string]string {
	t.Helper()

	db, err := database.Open(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return assignmentsByDate(t, db, start, end)
}

// assignmentsByDate returns the rota's rows per date: the original
// assignment and the cover, as "Alice" and "Bob (cover)".
func assignmentsByDate(t *testing.T, db *database.DB, start, end time.Time) map[string]string {
	t.Helper()

	rows, err := db.GetAssignmentsByDateRange(t.Context(),
		start.Format("2006-01-02"), end.Format("2006-01-02"))
	require.NoError(t, err)

	parts := map[string][]string{}
	for _, a := range rows {
		if a.IsCover {
			parts[a.Date] = append(parts[a.Date], a.MemberName+" (cover)")
			continue
		}
		parts[a.Date] = append(parts[a.Date], a.MemberName)
	}

	out := map[string]string{}
	for date, names := range parts {
		sort.Strings(names)
		out[date] = strings.Join(names, ", ")
	}
	return out
}
