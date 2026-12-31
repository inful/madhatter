package web

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLoadDashboardData_SeasonalMarkers_IntegrationFlow pins the
// wiring: the dashboard decides each seasonal marker's flag at the
// call site, and the call site is where a copy-paste slip would hide.
//
// The shared gate (seasonalMarkerFor) is tested on its own and the
// template attribute is tested on its own; neither of those reads the
// line that decides the flag. Changing that line to ignore the
// operator switch, or to read the wrong switch or the wrong day,
// left the whole package green.
//
// The instant is pinned in UTC on purpose: the dashboard reads the
// UTC clock (the app's day is the UTC day), so the window has to be
// checked against the UTC date — a local instant would put the test
// on the wrong day in half the world's timezones.
func TestLoadDashboardData_SeasonalMarkers_IntegrationFlow(t *testing.T) {
	cases := []struct {
		name       string
		now        time.Time
		vernal     bool
		summer     bool
		winter     bool
		wantVernal bool
		wantSummer bool
		wantWinter bool
	}{
		{
			name:       "VernalEquinoxFires",
			now:        time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC),
			vernal:     true,
			summer:     true,
			winter:     true,
			wantVernal: true,
		},
		{
			name:       "SummerSolsticeFires",
			now:        time.Date(2026, 6, 21, 12, 0, 0, 0, time.UTC),
			vernal:     true,
			summer:     true,
			winter:     true,
			wantSummer: true,
		},
		{
			name:       "WinterSolsticeFires",
			now:        time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC),
			vernal:     true,
			summer:     true,
			winter:     true,
			wantWinter: true,
		},
		{
			name:   "AnOrdinaryDayIsQuiet",
			now:    time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC),
			vernal: true,
			summer: true,
			winter: true,
		},
		{
			name:   "TheVernalSwitchSilencesIt",
			now:    time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC),
			vernal: false,
			summer: true,
			winter: true,
		},
		{
			name:   "TheSummerSwitchSilencesIt",
			now:    time.Date(2026, 6, 21, 12, 0, 0, 0, time.UTC),
			vernal: true,
			summer: false,
			winter: true,
		},
		{
			name:   "TheWinterSwitchSilencesIt",
			now:    time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC),
			vernal: true,
			summer: true,
			winter: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				db, h, cleanup := setupDashboardTestDB(t)
				t.Cleanup(cleanup)

				// setupDashboardTestDB builds the Handler through a
				// literal, so the fun-effects gates are Go zero
				// values (false). This test exercises the flag's
				// data flow, not the env-var resolution (the
				// handler_fun_effects_test.go covers that).
				h.vernalEquinoxEnabled = tc.vernal
				h.summerSolsticeEnabled = tc.summer
				h.winterSolsticeEnabled = tc.winter

				ctx := context.Background()
				testutil.PinClock(t, tc.now)

				data := map[string]any{}
				members, err := db.GetActiveTeamMembers(ctx)
				require.NoError(t, err)
				h.loadDashboardData(ctx, data, members)

				vernal, ok := data["FunEffectsVernalEquinox"].(bool)
				require.True(t, ok, "the dashboard must set the FunEffectsVernalEquinox flag")
				assert.Equal(t, tc.wantVernal, vernal,
					"the vernal equinox flag must follow the date and the operator switch")

				summer, ok := data["FunEffectsSummerSolstice"].(bool)
				require.True(t, ok, "the dashboard must set the FunEffectsSummerSolstice flag")
				assert.Equal(t, tc.wantSummer, summer,
					"the summer solstice flag must follow the date and the operator switch")

				winter, ok := data["FunEffectsWinterSolstice"].(bool)
				require.True(t, ok, "the dashboard must set the FunEffectsWinterSolstice flag")
				assert.Equal(t, tc.wantWinter, winter,
					"the winter solstice flag must follow the date and the operator switch")
			})
		})
	}
}
