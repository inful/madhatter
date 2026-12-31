package web

import "time"

// The fireworks window: New Year's Eve.
const newYearEveDay = 31

// isNewYearsEve reports whether t falls on New Year's Eve.
//
// The window is the night itself, by the operator's choice: no
// countdown before it and no run into the new year. The app's day is
// the UTC day, so the show is off from 00:00 UTC on 1 January.
func isNewYearsEve(t time.Time) bool {
	return t.Month() == time.December && t.Day() == newYearEveDay
}

// fireworksFor reports whether the New Year's Eve fireworks fire: the
// operator gate and the calendar window, and nothing else.
//
// The other three effect gates read the day's context — the team, the
// business day, the birthday — and this one reads none. It is
// computed apart from funEffectsFor for that reason, not to add a
// fifth parameter to a function whose signature is already long.
func fireworksFor(now time.Time, enabled bool) bool {
	return enabled && isNewYearsEve(now)
}
