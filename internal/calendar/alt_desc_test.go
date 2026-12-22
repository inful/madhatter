package calendar

import (
	"strings"
	"testing"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestICalGenerator_AltDescIsNotEscapedTwice pins the alt-desc body.
//
// The heading and paragraph helpers returned a plain string, so
// html/template escaped their markup a second time: the body carried
// "&lt;h3&gt;HAT day (Bob)&lt;/h3&gt;", and Outlook showed the literal
// text "<h3>HAT day (Bob)</h3>" instead of a heading and a paragraph.
//
// The text inside the markup is escaped once, by the helper — a
// member named 'Bob & "Al"' must not be able to inject markup.
func TestICalGenerator_AltDescIsNotEscapedTwice(t *testing.T) {
	generator := NewICalGenerator()

	assignment := database.RotaAssignment{
		ID:       "test-alt-desc",
		Date:     "2026-01-15",
		MemberID: "member-1",
	}
	require.NoError(t, generator.AddAssignment(assignment, `Bob & "Al"`))

	icalStr, err := generator.Serialize()
	require.NoError(t, err)

	body := altDescValue(t, icalStr)
	assert.Contains(t, body, "<h3>", "the markup must not be escaped a second time: %s", body)
	assert.NotContains(t, body, "&lt;h3&gt;", "the markup must not be escaped a second time: %s", body)
	assert.NotContains(t, body, `Bob & "Al"`,
		"the text inside the markup is escaped: %s", body)
}

// altDescValue returns the X-ALT-DESC body from a serialized
// calendar, with the line folding undone.
func altDescValue(t *testing.T, icalStr string) string {
	t.Helper()
	// The serializer folds a long line with a newline and two
	// spaces.
	unfolded := strings.ReplaceAll(icalStr, "\r\n ", "")
	unfolded = strings.ReplaceAll(unfolded, "\n  ", "")
	for line := range strings.SplitSeq(unfolded, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "X-ALT-DESC") {
			_, value, found := strings.Cut(line, ":")
			require.True(t, found, "the X-ALT-DESC line must have a value")
			return value
		}
	}
	t.Fatalf("no X-ALT-DESC in the calendar:\n%s", icalStr)
	return ""
}
