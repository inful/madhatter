package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestVocabulary_OneSetAcrossThePages pins the shared vocabulary for
// the states. The pages used to name the same states three ways, so
// a user had to learn three vocabularies for one domain:
//
//   - the dashboard said "WFH", "Away" and "On leave" (the last one
//     in the legend, the first two in the cells);
//   - the leave pages said "Working from home", "On leave" and
//     "Waiting for an admin";
//   - the WFH pages said "pending", "approved", "denied" and
//     "withdrawn" in lower case.
//
// The set is now: On-site, Working from home, Away, Conference, and
// Waiting for a decision / Approved / Declined / Withdrawn. This
// test is the drift guard: the retired words must not come back.
//
// The patterns are the visible-text forms (">On leave<"), so a
// comment that mentions the old word does not fail the build.
func TestVocabulary_OneSetAcrossThePages(t *testing.T) {
	retired := []string{
		">On leave<",
		">Pending<",
		">Denied<",
		">Admin WFH<",
		">@conference<",
		"Waiting for an admin",
		"waiting for an admin",
	}

	entries, err := os.ReadDir("templates")
	require.NoError(t, err)

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".html") {
			continue
		}
		path := filepath.Join("templates", entry.Name())
		content, readErr := os.ReadFile(path) //nolint:gosec // G304: a fixed path inside the package directory
		require.NoError(t, readErr)
		body := string(content)
		for _, word := range retired {
			assert.NotContains(t, body, word,
				"%s still uses the retired word %q — the pages share one vocabulary now", path, word)
		}
	}
}
