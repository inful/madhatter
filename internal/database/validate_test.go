package database

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRejectControlCharacters_RejectsTheInjectionVectors pins the
// characters that would break the structure of a line in the ICS feed
// or of an email address.
func TestRejectControlCharacters_RejectsTheInjectionVectors(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"LF", "Ali\nce"},
		{"CRLF", "Ali\r\nce"},
		{"CR", "Ali\rce"},
		{"NUL", "Ali\x00ce"},
		{"tab", "Ali\tce"},
		{"DEL", "Ali\x7fce"},
		{"C1", "Ali\xc2\x9fce"}, // U+009F (C1 control) encoded as UTF-8
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := RejectControlCharacters("name", tc.input)
			require.Error(t, err, "a name containing %q must be rejected", tc.input)
			assert.True(t,
				strings.Contains(err.Error(), "control") || strings.Contains(err.Error(), "invalid"),
				"the error should name the control character: %v", err)
			assert.Contains(t, err.Error(), "name",
				"the error should name the field that was refused")
		})
	}
}

// TestRejectControlCharacters_AcceptsHumanNames pins that the check
// does not reject legitimate input: international names, punctuation
// and the non-breaking space all pass.
func TestRejectControlCharacters_AcceptsHumanNames(t *testing.T) {
	cases := []string{
		"Alice",
		"Ava Müller",
		"José García",
		"李雷",
		"O'Brien",
		"Anne-Marie",
		"Anne\u2009Marie", // narrow no-break space (U+2009)
	}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			assert.NoError(t, RejectControlCharacters("name", name),
				"a name with international characters must be accepted: %q", name)
		})
	}
}
