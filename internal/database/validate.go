package database

import "fmt"

// RejectControlCharacters returns an error if value contains any C0
// (0x00-0x1F) or C1 (0x80-0x9F) control code point.
//
// Whitespace ASCII chars like space and tab are themselves C0
// (0x09, 0x20) — we treat space as legitimate and only reject the 30
// control characters that are syntactically meaningless in human
// names. Tab and newline are also rejected: tabs don't belong in
// display names, and newlines are the CRLF-injection vector.
//
// A name that carries a CRLF is a name that can forge an event in
// every calendar client's feed: the ICS SUMMARY is a line, and a
// newline inside the name ends it. The check lives here so every
// write path refuses the same values — the web form and the API
// validate before they get there, and the storage layer refuses it
// for the paths that do not (the OAuth sign-up and the CLI).
func RejectControlCharacters(field, value string) error {
	for _, r := range value {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			return fmt.Errorf("%s contains a disallowed control character (tab/newline/CR)", field)
		case r < 0x20: //nolint:mnd // explicit literal makes the C0 boundary obvious
			return fmt.Errorf("%s contains a disallowed control character (0x%02X)", field, r)
		case r >= 0x7F && r <= 0x9F:
			return fmt.Errorf("%s contains a disallowed C1 control character (U+%04X)", field, r)
		}
	}
	return nil
}
