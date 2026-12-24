// Package dates holds the date rules the app shares.
//
// The app's day is the UTC day: the WFH service, the calendar feeds
// and the database's own date('now') all work in UTC, so a server in
// another timezone would otherwise schedule a different day from the
// leave rules. The helpers here read the weekday of the time they are
// given — the callers pass the UTC date they mean.
package dates

import "time"

// HoursPerDay is how many hours a day has.
//
// It lives here because the app's day is the UTC day and several
// places need to round a time to the day: truncating to midnight,
// converting a Julian day number back into a time, counting the days
// between two dates. The constant was declared in seven packages.
const HoursPerDay = 24

// IsWeekend reports whether the date falls on a Saturday or a Sunday.
//
// The rule lives in one place so that every part of the app agrees on
// which days carry no duty: the rota, the WFH rules, the dashboard,
// the leave guidance and the holiday calendar.
func IsWeekend(t time.Time) bool {
	day := t.Weekday()
	return day == time.Saturday || day == time.Sunday
}

// IsLeapYear reports whether year is a leap year: every fourth year,
// except the centuries, unless they are divisible by 400.
//
// The rule lives here so the database's birthday anchor and the
// calendar feed's birthday anchor cannot disagree about the 29th of
// February.
func IsLeapYear(year int) bool {
	return year%4 == 0 && (year%100 != 0 || year%400 == 0)
}

// Today returns the app's day: midnight UTC of the current UTC day.
//
// The app's day is the UTC day, so the helper lives with the other
// date rules instead of being copied into each package that needs it.
func Today() time.Time {
	now := time.Now().UTC()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}
