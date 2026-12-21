package cmd

import (
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWFHReport_NotifierBuildFailure_ExitsNonZero pins the exit code
// of the WFH report command when the notification cannot be wired.
//
// The command used to log the failure and carry on: it printed
// "WFH for <id> on <date>: approved" and exited 0, so a script that
// reported a WFH for someone away looked successful while the
// notification went nowhere. The row went to the outbox for a channel
// the running server does not have, and the server's worker marked it
// dead.
func TestWFHReport_NotifierBuildFailure_ExitsNonZero(t *testing.T) {
	bin := buildCLI(t)
	dbPath := migratedDBPath(t)

	// A channel list the config cannot satisfy: 'email' is requested
	// as a channel but NOTIFY_EMAIL_ENABLED is false, so the notifier
	// cannot be built.
	//nolint:gosec // G204: the arguments are literals from this test.
	cmd := exec.CommandContext(t.Context(), bin, "wfh", "report", "alice@example.com")
	cmd.Env = append(
		os.Environ(),
		"DATABASE_PATH="+dbPath,
		"NOTIFY_CHANNELS=email",
		"NOTIFY_EMAIL_ENABLED=false",
	)
	out, err := cmd.CombinedOutput()

	require.Error(t, err, "the command must fail; output: %s", out)
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	assert.NotZero(t, exitErr.ExitCode(), "the command must exit non-zero; output: %s", out)
	assert.NotContains(t, string(out), ": approved",
		"the command must not report success; output: %s", out)
	assert.Contains(t, string(out), "notification",
		"the refusal must say why; output: %s", out)
}

// TestWFHReport_WorkingNotifier_ReportsTheOutcome is the other half:
// with a notifier that builds, the command still does its job and
// exits 0.
//
// The status itself is not asserted: the settlement decides it from the
// day's coverage, and that depends on the date the test runs on.
func TestWFHReport_WorkingNotifier_ReportsTheOutcome(t *testing.T) {
	// The command reports WFH for TODAY, and a weekend day is
	// refused: there is no on-site capacity to consume on a day the
	// office is closed.
	if now := time.Now().UTC().Weekday(); now == time.Saturday || now == time.Sunday {
		t.Skip("wfh report refuses weekends; test requires today to be a business day")
	}

	bin := buildCLI(t)
	dbPath := migratedDBPath(t)

	// The log channel needs no configuration, so the notifier builds.
	//nolint:gosec // G204: the arguments are literals from this test.
	cmd := exec.CommandContext(t.Context(), bin, "wfh", "report", "alice@example.com")
	cmd.Env = append(
		os.Environ(),
		"DATABASE_PATH="+dbPath,
		"NOTIFY_CHANNELS=log",
		"NOTIFY_EMAIL_ENABLED=false",
	)
	out, err := cmd.CombinedOutput()

	require.NoError(t, err, "the command must succeed; output: %s", out)
	assert.Contains(t, string(out), "WFH for ",
		"the command must report the outcome; output: %s", out)
}
