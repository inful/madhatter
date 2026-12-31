package web

import "time"

// The days the app treats as the year's turning points: the two
// equinoxes and the two solstices.
//
// Fixed days, the way the autumnal equinox already was: the real
// dates drift by a day around these — the March equinox falls
// between the 19th and the 21st, the June solstice between the 20th
// and the 22nd — and a fixed day keeps the effect reproducible
// instead of ephemeris-driven.
const (
	// vernalEquinoxDay is the first day of spring in the Northern
	// Hemisphere.
	vernalEquinoxDay = 20
	// summerSolsticeDay is the longest day of the year in the
	// Northern Hemisphere.
	summerSolsticeDay = 21
	// autumnalEquinoxDay is the calendar day the dashboard treats as
	// the first day of autumn in the Northern Hemisphere. September
	// 23 is the conventional "first day of autumn" date in the
	// user-facing calendar. Users in the Southern Hemisphere get the
	// wrong season but the effect still fires — a deliberate scope
	// cut documented in the README.
	autumnalEquinoxDay = 23
	// winterSolsticeDay is the shortest day of the year in the
	// Northern Hemisphere.
	winterSolsticeDay = 21
)

// seasonalMarkerFor reports whether the marker on the given month and
// day fires: the operator switch and the calendar window, and
// nothing else.
//
// The other effect gates read the day's context — the team, the
// business day, the birthday — and these read none. A solstice is a
// marker of the year, not a team celebration, and each of these dates
// falls on a weekend about one year in three, where a team gate would
// silently do nothing.
//
// The autumnal equinox is the exception: it keeps its own gate (the
// whole team on-site on a business day), so its flag is computed in
// funEffectsFor rather than here. Its day constant lives here with
// its three siblings.
func seasonalMarkerFor(now time.Time, month time.Month, day int, enabled bool) bool {
	return enabled && now.Month() == month && now.Day() == day
}
