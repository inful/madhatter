package cmd

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// repoRoot returns the module root (where go.mod lives) so the CLI
// can be built from the same context the production binary is.
func repoRoot(t *testing.T) string {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Clean(filepath.Join(filepath.Dir(filename), ".."))
}

// buildCLI builds the binary once for the exit-code tests. The
// command's exit code is part of its contract, so the test has to
// run the real process — there is no way to observe os.Exit from
// inside the process that calls it.
func buildCLI(t *testing.T) string {
	t.Helper()

	bin := filepath.Join(t.TempDir(), "madhatter")
	//nolint:gosec // G204: the arguments are literals and the output path is a test-owned temp dir.
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", bin, ".")
	cmd.Dir = repoRoot(t)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "go build failed: %s", out)
	return bin
}

// migratedDBPath creates a migrated database with one team member in
// a temp dir and returns its path. The CLI refuses a DATABASE_PATH
// that does not exist, so the file has to be there before the command
// runs; the member has to be there too, or the engine fails with
// "no such table: team_members" and the exit code says nothing about
// the date range.
func migratedDBPath(t *testing.T) string {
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
	_, err = db.AddTeamMember(t.Context(), "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	return dbPath
}

// TestParseScheduleRange_RejectsBadInput pins the range validation.
// The parse error used to be discarded, so a bad date became the
// zero time and the engine walked from year 1.
func TestParseScheduleRange_RejectsBadInput(t *testing.T) {
	tests := []struct {
		name  string
		start string
		end   string
		want  string
	}{
		{"bad start", "not-a-date", "2026-12-31", "invalid start date"},
		{"bad end", "2026-01-01", "not-a-date", "invalid end date"},
		{"end before start", "2026-12-31", "2026-01-01", "must not be before"},
		{"unbounded range", "1900-01-01", "2100-01-01", "too long"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := parseScheduleRange(tc.start, tc.end)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// TestParseScheduleRange_AcceptsAValidRange pins the happy path: a
// range inside the limit parses.
func TestParseScheduleRange_AcceptsAValidRange(t *testing.T) {
	start, end, err := parseScheduleRange("2026-01-01", "2026-12-31")
	require.NoError(t, err)
	assert.Equal(t, "2026-01-01", start.Format(dateLayout))
	assert.Equal(t, "2026-12-31", end.Format(dateLayout))
}

// TestScheduleGenerate_BadRangeExitsNonZero pins the exit code of
// the command itself. A bad end date used to generate nothing and
// report "Schedule generated from 2026-01-01 to 2026-13-45" with
// exit 0; a valid but unbounded pair wrote one assignment row per
// day for two centuries and reported success.
func TestScheduleGenerate_BadRangeExitsNonZero(t *testing.T) {
	bin := buildCLI(t)
	dbPath := migratedDBPath(t)

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"invalid start", []string{"schedule", "generate", "2026-13-45", "2026-12-31"}, "invalid start date"},
		{"invalid end", []string{"schedule", "generate", "2026-01-01", "2026-13-45"}, "invalid end date"},
		{"end before start", []string{"schedule", "generate", "2026-12-31", "2026-01-01"}, "must not be before"},
		{"unbounded range", []string{"schedule", "generate", "1900-01-01", "2100-01-01"}, "too long"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The timeout is the safety net: without the range check
			// the engine walks from year 1 and the command runs for
			// minutes instead of refusing.
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			defer cancel()

			//nolint:gosec // G204: the arguments come from the test table above, not from user input.
			cmd := exec.CommandContext(ctx, bin, tc.args...)
			cmd.Env = append(os.Environ(), "DATABASE_PATH="+dbPath)
			out, err := cmd.CombinedOutput()

			require.Error(t, err, "the command must fail; output: %s", out)
			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr)
			assert.NotZero(t, exitErr.ExitCode(), "the command must exit non-zero; output: %s", out)
			assert.Contains(t, string(out), "schedule generate:",
				"the refusal must say why; output: %s", out)
			assert.Contains(t, string(out), tc.want,
				"the refusal must name the reason; output: %s", out)
		})
	}

	// Nothing may have been written.
	db, err := database.Open(dbPath)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	assignments, err := db.GetAssignmentsByDateRange(t.Context(), "0001-01-01", "9999-12-31")
	require.NoError(t, err)
	assert.Empty(t, assignments, "a refused range must not write assignments")
}
