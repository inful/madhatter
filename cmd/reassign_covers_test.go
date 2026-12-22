package cmd

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nextWeekday returns a weekday at least a week out. The cover
// scheduler skips weekends (and holidays), so a test leave on a
// Saturday would never reach the cover insert.
func nextWeekday(t *testing.T) time.Time {
	t.Helper()
	d := time.Now().UTC().AddDate(0, 0, 7)
	for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
		d = d.AddDate(0, 0, 1)
	}
	return d
}

// TestReassignCovers_FailedLeaveExitsNonZero pins the exit code of
// the reassign-covers command.
//
// The command printed "N leaves processed, M covers changed" and
// exited 0 even when leaves had failed to process: the per-leave
// failures were collected in the result and never read. A nightly
// cron therefore reported success while covers were missing.
func TestReassignCovers_FailedLeaveExitsNonZero(t *testing.T) {
	bin := buildCLI(t)

	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "support_rota.db")

	db, err := database.New(dbPath)
	require.NoError(t, err)

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	day := nextWeekday(t)
	dayStr := day.Format("2006-01-02")
	_, err = db.CreateRotaAssignment(ctx, dayStr, aliceID, false, nil)
	require.NoError(t, err)

	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, dayStr, dayStr, "leave")
	require.NoError(t, err)

	// The cover insert fails, so the leave cannot be processed.
	_, err = db.ExecContext(ctx, `
		CREATE TRIGGER block_cover_insert BEFORE INSERT ON rota_assignments
		WHEN NEW.is_cover = 1
		BEGIN
			SELECT RAISE(ABORT, 'cover insert blocked by the test');
		END;
	`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	//nolint:gosec // G204: the arguments are literals and the path is a test-owned temp dir.
	cmd := exec.CommandContext(t.Context(), bin, "reassign-covers")
	cmd.Env = append(os.Environ(), "DATABASE_PATH="+dbPath)
	out, err := cmd.CombinedOutput()

	require.Error(t, err, "the command must fail; output: %s", out)
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	assert.NotZero(t, exitErr.ExitCode(), "the command must exit non-zero; output: %s", out)
	assert.Contains(t, string(out), leaveID,
		"the failure must name the leave that could not be processed; output: %s", out)
}
