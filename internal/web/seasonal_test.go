package web

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestSeasonalMarkerFor_TheWindows pins the gate the year's turning
// points share: the month and the day must both match, and nothing
// else does.
//
// The window is the whole of the marker — no team, no business day —
// so a marker that falls on a weekend still fires.
func TestSeasonalMarkerFor_TheWindows(t *testing.T) {
	cases := []struct {
		name  string
		now   time.Time
		month time.Month
		day   int
		want  bool
	}{
		{"VernalEquinox", time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC), time.March, 20, true},
		{"VernalEquinoxTheDayBefore", time.Date(2026, 3, 19, 12, 0, 0, 0, time.UTC), time.March, 20, false},
		{"VernalEquinoxTheDayAfter", time.Date(2026, 3, 21, 12, 0, 0, 0, time.UTC), time.March, 20, false},
		{"SummerSolstice", time.Date(2026, 6, 21, 12, 0, 0, 0, time.UTC), time.June, 21, true},
		{"SummerSolsticeTheDayBefore", time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC), time.June, 21, false},
		{"AutumnalEquinox", time.Date(2026, 9, 23, 12, 0, 0, 0, time.UTC), time.September, 23, true},
		{"AutumnalEquinoxTheDayBefore", time.Date(2026, 9, 22, 12, 0, 0, 0, time.UTC), time.September, 23, false},
		{"WinterSolstice", time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC), time.December, 21, true},
		{"WinterSolsticeTheDayBefore", time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC), time.December, 21, false},
		{"AnotherDayInTheMonth", time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC), time.June, 21, false},
		{"AnotherMonth", time.Date(2026, 7, 21, 12, 0, 0, 0, time.UTC), time.June, 21, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, seasonalMarkerFor(tc.now, tc.month, tc.day, true),
				"a marker must fire on its own day and nowhere else")
		})
	}
}

// TestSeasonalMarkerFor_TheOperatorSwitch pins the escape hatch: an
// operator who finds a marker distracting silences it with one
// environment variable, and the day does not matter.
func TestSeasonalMarkerFor_TheOperatorSwitch(t *testing.T) {
	vernal := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)

	assert.True(t, seasonalMarkerFor(vernal, time.March, 20, true),
		"the marker must fire on its day when the switch is on")
	assert.False(t, seasonalMarkerFor(vernal, time.March, 20, false),
		"the switch must silence the marker on its own day")
}
