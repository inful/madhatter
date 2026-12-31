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

// TestLoadDashboardData_Fireworks_IntegrationFlow pins the wiring:
// the dashboard decides the fireworks flag at the call site, and the
// call site is where a copy-paste slip would hide.
//
// The pure gate (fireworksFor) is tested on its own, and the template
// attribute is tested on its own; neither of those reads the line
// that decides the flag. Changing that line to ignore the operator
// switch, or to read the wrong switch, left the whole package green.
//
// The instant is pinned in UTC on purpose: the dashboard reads the
// UTC clock (the app's day is the UTC day), so the window has to be
// checked against the UTC date — a local instant would put the test
// on the wrong day in half the world's timezones.
func TestLoadDashboardData_Fireworks_IntegrationFlow(t *testing.T) {
	cases := []struct {
		name    string
		now     time.Time
		enabled bool
		want    bool
	}{
		{
			name:    "NewYearsEveFires",
			now:     time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC),
			enabled: true,
			want:    true,
		},
		{
			name:    "TheDayBeforeIsQuiet",
			now:     time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC),
			enabled: true,
			want:    false,
		},
		{
			name:    "TheSwitchSilencesIt",
			now:     time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC),
			enabled: false,
			want:    false,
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
				h.fireworksEnabled = tc.enabled

				ctx := context.Background()
				testutil.PinClock(t, tc.now)

				data := map[string]any{}
				members, err := db.GetActiveTeamMembers(ctx)
				require.NoError(t, err)
				h.loadDashboardData(ctx, data, members)

				got, ok := data["FunEffectsFireworks"].(bool)
				require.True(t, ok, "the dashboard must set the FunEffectsFireworks flag")
				assert.Equal(t, tc.want, got,
					"the fireworks flag must follow the date and the operator switch")
			})
		})
	}
}
