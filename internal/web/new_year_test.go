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
// countdown before it, no run into the new year.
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
			assert.Equal(t, tc.want, fireworksFor(tc.day, true),
				"the show must fire on 31 December and nowhere else")
		})
	}
}

// TestFireworksFor_TheOperatorSwitch pins the escape hatch: an
// operator who finds the show distracting silences it for the night
// with one environment variable.
func TestFireworksFor_TheOperatorSwitch(t *testing.T) {
	eve := time.Date(2026, 12, 31, 20, 0, 0, 0, time.UTC)
	assert.False(t, fireworksFor(eve, false),
		"FIREWORKS_ENABLED=false must silence the show on New Year's Eve")
}
