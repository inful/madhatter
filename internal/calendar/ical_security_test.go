package calendar

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSanitizeICalText_StripsLineBreaks pins the security
// review finding #7 output-sanitization leg: the ICS
// generator must defensively strip CRLF and NUL from any
// user-controlled string before it ends up in an event
// field. The form-layer validation added in web/team_handlers
// is the primary defense; this is a belt-and-braces guard in
// case data slips in via a different path (CSV import,
// future API, direct DB write).
func TestSanitizeICalText_StripsLineBreaks(t *testing.T) {
	cases := []struct {
		name string
		in   string
		out  string
	}{
		{"plain text", "Alice", "Alice"},
		{"LF in middle", "Ali\nce", "Ali ce"},
		{"CRLF in middle", "Ali\r\nce", "Ali ce"},
		{"CR alone", "Ali\rce", "Ali ce"},
		{"NUL in middle", "Ali\x00ce", "Alice"},
		{"multiple newlines", "A\nB\r\nC", "A B C"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.out, sanitizeICalText(tc.in),
				"sanitizeICalText(%q) must produce %q without the line-break / NUL bytes", tc.in, tc.out)
		})
	}
}

// TestAddAssignmentWithSnapshot_StripsControlCharsFromName pins
// the end-to-end behavior: even if a control character reaches
// the ICS generator (bypassing the form-layer check), the
// emitted ICS stream must contain exactly one BEGIN:VEVENT
// line and exactly one END:VEVENT line — CRLF injection would
// inflate those counts. The check counts *line-prefix* matches
// (any line that starts with "BEGIN:VEVENT" or "END:VEVENT"),
// not raw substring matches, because the sanitized payload is
// allowed to contain the substring as data on a different
// line.
func TestAddAssignmentWithSnapshot_StripsControlCharsFromName(t *testing.T) {
	g := NewICalGenerator()
	assignment := database.RotaAssignment{
		ID:   "test-1",
		Date: "2026-01-15",
	}
	// Inject a name with a CRLF — would otherwise produce:
	//   SUMMARY:HAT day (Ali\r\nSUMMARY:forged\r\nBEGIN:VEVENT\r\n...)
	const malicious = "Ali\r\nSUMMARY:forged\r\nBEGIN:VEVENT"
	err := g.AddAssignmentWithSnapshot(assignment, malicious, &presenceSnapshot{Date: "2026-01-15"})
	require.NoError(t, err)

	serialized, err := g.Serialize()
	require.NoError(t, err)

	// Count ICS lines whose first non-whitespace token is
	// BEGIN:VEVENT or END:VEVENT. Anything else is data and
	// is allowed to contain those substrings after the
	// sanitization collapsed the newlines into spaces.
	beginCount := 0
	endCount := 0
	for line := range strings.SplitSeq(serialized, "\n") {
		// The ical library may fold lines by inserting a
		// single space at the start of a continuation line.
		// Strip that and the trailing CR before checking the
		// first token.
		trimmed := strings.TrimRight(line, "\r")
		if strings.HasPrefix(trimmed, "BEGIN:VEVENT") {
			beginCount++
		}
		if strings.HasPrefix(trimmed, "END:VEVENT") {
			endCount++
		}
	}
	assert.Equal(t, 1, beginCount,
		"the ICS must contain exactly one BEGIN:VEVENT line, got %d. The serialized output:\n%s",
		beginCount, serialized)
	assert.Equal(t, 1, endCount,
		"the ICS must contain exactly one END:VEVENT line, got %d", endCount)
}

// TestAddLeaveEventWithSnapshot_StripsControlCharsFromLeaveType
// is the parallel test for the leave event path. A leave_type
// like "sick\r\nSUMMARY:forged" must be sanitized before
// reaching event.Summary.
func TestAddLeaveEventWithSnapshot_StripsControlCharsFromLeaveType(t *testing.T) {
	g := NewICalGenerator()
	err := g.AddLeaveEventWithSnapshot(
		"leave-1", "Alice", "sick\r\nSUMMARY:forged",
		time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 16, 0, 0, 0, 0, time.UTC),
		&presenceSnapshot{Date: "2026-01-15"},
	)
	require.NoError(t, err)

	serialized, err := g.Serialize()
	require.NoError(t, err)

	for line := range strings.SplitSeq(serialized, "\n") {
		assert.NotEqual(t, "SUMMARY:forged", strings.TrimRight(line, "\r"),
			"forged leave summary must not appear on its own line: %q", line)
	}
}

// TestAddWFHEventWithSnapshot_StripsControlCharsFromName is the
// parallel test for the WFH event path. The ICS library escapes LF
// but not CR, so a name carrying a bare CR produced a forged
// SUMMARY line in the member's own feed. The UID carried the raw
// name too.
func TestAddWFHEventWithSnapshot_StripsControlCharsFromName(t *testing.T) {
	g := NewICalGenerator()
	const malicious = "Ali\rSUMMARY:forged"

	err := g.AddWFHEventWithSnapshot(malicious,
		time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC), "ad_hoc", false,
		&presenceSnapshot{Date: "2026-01-15"})
	require.NoError(t, err)

	serialized, err := g.Serialize()
	require.NoError(t, err)

	for line := range strings.SplitSeq(serialized, "\n") {
		trimmed := strings.TrimRight(line, "\r")
		assert.False(t, strings.HasPrefix(trimmed, "SUMMARY:forged"),
			"a bare CR must not start a new ICS property line, got: %s", trimmed)
	}
	assert.NotContains(t, serialized, "Ali\r",
		"no CR may survive into the serialized ICS")
}

// TestAddHolidayWithSnapshot_StripsControlCharsFromName is the same
// check for the holiday path: the name comes from an external iCal
// feed, which may be fetched over http.
func TestAddHolidayWithSnapshot_StripsControlCharsFromName(t *testing.T) {
	g := NewICalGenerator()
	const malicious = "Xmas\rSUMMARY:forged"

	err := g.AddHolidayWithSnapshot(malicious,
		time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC),
		&presenceSnapshot{Date: "2026-12-25"})
	require.NoError(t, err)

	serialized, err := g.Serialize()
	require.NoError(t, err)

	for line := range strings.SplitSeq(serialized, "\n") {
		trimmed := strings.TrimRight(line, "\r")
		assert.False(t, strings.HasPrefix(trimmed, "SUMMARY:forged"),
			"a bare CR must not start a new ICS property line, got: %s", trimmed)
	}
	assert.NotContains(t, serialized, "Xmas\r",
		"no CR may survive into the serialized ICS")
}

// TestAddLeaveEventWithSnapshot_SanitizesMemberName pins the member
// name that reaches the leave template's {{.MemberName}} field. The
// summary and the base text were sanitized, but the template payload
// carried the raw name: a CR in it started a new ICS content line, so
// the rest of the name became a forged property. The web form rejects
// control characters in a name; the API does not, so the generator is
// the last line of defense.
func TestAddLeaveEventWithSnapshot_SanitizesMemberName(t *testing.T) {
	tmp := t.TempDir()
	textPath := filepath.Join(tmp, "leave.txt.tmpl")
	require.NoError(t, writeFile(textPath, "LEAVE FOR {{.MemberName}} ON {{.Date}}"))

	g, err := newSupportGenerator(SupportCalendarOptions{LeaveTemplateTextPath: textPath})
	require.NoError(t, err)

	const malicious = "Alice\rX-EVIL: injected"
	err = g.AddLeaveEventWithSnapshot("leave-1", malicious, "leave",
		time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 16, 0, 0, 0, 0, time.UTC),
		&presenceSnapshot{Date: "2026-01-15"})
	require.NoError(t, err)

	serialized, err := g.Serialize()
	require.NoError(t, err)

	assert.NotContains(t, serialized, "Alice\r",
		"no CR may survive into the serialized ICS")
	for line := range strings.SplitSeq(serialized, "\n") {
		trimmed := strings.TrimRight(line, "\r")
		assert.False(t, strings.HasPrefix(trimmed, "X-EVIL"),
			"a bare CR must not start a new ICS property line, got: %s", trimmed)
	}
}
