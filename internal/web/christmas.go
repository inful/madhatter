package web

import "time"

// The festive window. The Christmas theme runs from 18 December
// through 24 December, inclusive.
const (
	christmasThemeFirstDay = 18
	christmasThemeLastDay  = 24
)

// isChristmasSeason reports whether t falls inside the festive
// window — 18 December through 24 December, inclusive. Both bounds
// are closed: the theme starts seven days before Christmas Day and
// switches off again on the 25th.
func isChristmasSeason(t time.Time) bool {
	return t.Month() == time.December &&
		t.Day() >= christmasThemeFirstDay &&
		t.Day() <= christmasThemeLastDay
}
