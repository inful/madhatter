package web

import "time"

// The festive window. The Christmas theme runs from 1 December
// through 25 December, inclusive.
const (
	christmasThemeFirstDay = 1
	christmasThemeLastDay  = 25
)

// isChristmasSeason reports whether t falls inside the festive
// window — 1 December through 25 December, inclusive. Both bounds
// are closed: the theme is on for Christmas Day itself and
// switches off again on the 26th.
func isChristmasSeason(t time.Time) bool {
	return t.Month() == time.December &&
		t.Day() >= christmasThemeFirstDay &&
		t.Day() <= christmasThemeLastDay
}
