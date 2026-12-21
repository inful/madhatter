package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/inful/madhatter/internal/database"
)

// TestCalendarExport_CreatesNoSubscription pins that the export command
// leaves the subscription table alone.
//
// The export wrote the ICS from the member's assignments, which needs
// no subscription token — but it created one and threw the token away.
// Every export run left an unused live credential in
// calendar_subscriptions: a working URL for somebody's rota, for ever.
func TestCalendarExport_CreatesNoSubscription(t *testing.T) {
	bin := buildCLI(t)
	dbPath := migratedDBPath(t)

	outFile := filepath.Join(t.TempDir(), "alice.ics")
	//nolint:gosec // G204: the arguments are literals from this test.
	cmd := exec.CommandContext(t.Context(), bin, "calendar", "export", "alice@example.com", outFile)
	cmd.Env = append(os.Environ(), "DATABASE_PATH="+dbPath)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "the export must succeed; output: %s", out)

	db, err := database.Open(dbPath)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	subs, err := db.GetAllSubscriptions(t.Context())
	require.NoError(t, err)
	assert.Empty(t, subs, "the export must not create a subscription")
}

// TestCalendarSubscribe_PrintsTheServersBaseURL pins the URL the
// command prints.
//
// It was hardcoded to http://localhost:8080, which only works on the
// server's own machine: a calendar client on anybody else's desk
// could not fetch the feed. The URL is built from the app's public
// origin (NOTIFY_PUBLIC_BASE_URL, falling back to NOTIFY_BASE_URL).
func TestCalendarSubscribe_PrintsTheServersBaseURL(t *testing.T) {
	bin := buildCLI(t)
	dbPath := migratedDBPath(t)

	//nolint:gosec // G204: the arguments are literals from this test.
	cmd := exec.CommandContext(t.Context(), bin, "calendar", "subscribe", "alice@example.com")
	cmd.Env = append(
		os.Environ(),
		"DATABASE_PATH="+dbPath,
		"NOTIFY_PUBLIC_BASE_URL=https://rota.example.com",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "the command must succeed; output: %s", out)

	assert.Contains(t, string(out), "https://rota.example.com/calendar/",
		"the printed URL must point at the server, not at localhost; output: %s", out)
	assert.NotContains(t, string(out), "http://localhost:8080/calendar/",
		"the hardcoded localhost URL must be gone; output: %s", out)
}
