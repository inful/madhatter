package errreport

import (
	"testing"

	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCaptureBrowserError_ReportsTheBrowserFailure pins that a
// failure the browser reported reaches the tracker, and that the event
// says where it came from: the tag that tells a browser failure apart
// from a server failure, the page it happened on, and where in the
// file it broke.
func TestCaptureBrowserError_ReportsTheBrowserFailure(t *testing.T) {
	tracker, dsn := testutil.NewFakeTracker(t)
	initReporting(t, dsn)

	CaptureBrowserError(t.Context(), BrowserError{
		Kind:    "error",
		Name:    "TypeError",
		Message: "Cannot read properties of undefined (reading 'id')",
		Source:  "/static/js/dashboard.js",
		Line:    42,
		Column:  7,
		URL:     "/dashboard",
		Stack:   "TypeError: Cannot read properties of undefined\n    at render (/static/js/dashboard.js:42:7)",
	})

	tracker.Flush()
	envelopes := tracker.Received()
	require.Len(t, envelopes, 1, "a browser failure must produce exactly one event")
	event := envelopes[0]
	assert.Contains(t, event, "frontend", "the event must say it came from the browser")
	assert.Contains(t, event, "javascript", "the event must be filed as a browser failure, not a Go one")
	assert.Contains(t, event, "TypeError", "the event must carry the browser's own error name")
	assert.Contains(t, event, "Cannot read properties of undefined", "the event must carry the message")
	assert.Contains(t, event, "dashboard.js", "the event must carry where it broke")
	assert.Contains(t, event, "/dashboard", "the event must carry the page it happened on")
}

// TestCaptureBrowserError_DisabledIsInert pins that with reporting
// off the browser's failures go nowhere — no network, no panic.
func TestCaptureBrowserError_DisabledIsInert(t *testing.T) {
	t.Setenv(envDSN, "")
	require.NoError(t, Init())

	assert.NotPanics(t, func() {
		CaptureBrowserError(t.Context(), BrowserError{Message: "boom"})
	})
}
