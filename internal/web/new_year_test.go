package web

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestFireworksFor_TheWindowIsNewYearsEve pins the window: the show
// fires on 31 December and nowhere else.
//
// The window is the night itself, by the operator's choice — no
// countdown before it and no run into the new year. The gate is the
// shared seasonal one, the same the year's other markers use.
func TestFireworksFor_TheWindowIsNewYearsEve(t *testing.T) {
	cases := []struct {
		name string
		day  time.Time
		want bool
	}{
		{"NewYearsEve", time.Date(2026, 12, 31, 20, 0, 0, 0, time.UTC), true},
		{"NewYearsEveLate", time.Date(2026, 12, 31, 23, 59, 0, 0, time.UTC), true},
		{"DayBefore", time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC), false},
		{"NewYearsDay", time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC), false},
		{"DecemberMid", time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC), false},
		{"OtherMonth", time.Date(2026, 7, 31, 12, 0, 0, 0, time.UTC), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, seasonalMarkerFor(tc.day, time.December, newYearEveDay, true),
				"the show must fire on 31 December and nowhere else")
		})
	}
}

// TestFireworksFor_TheOperatorSwitch pins the escape hatch: an
// operator who finds the show distracting silences it for the night
// with one environment variable.
func TestFireworksFor_TheOperatorSwitch(t *testing.T) {
	eve := time.Date(2026, 12, 31, 20, 0, 0, 0, time.UTC)
	assert.False(t, seasonalMarkerFor(eve, time.December, newYearEveDay, false),
		"FIREWORKS_ENABLED=false must silence the show on New Year's Eve")
}
