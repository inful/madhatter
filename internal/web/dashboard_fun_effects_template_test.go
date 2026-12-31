package web

import (
	"net/http/httptest"
	"testing"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// funEffectsFlags are the dashboard's fun-effects data-map keys — the
// flags the hidden config div renders as data-* attributes.
var funEffectsFlags = []string{
	"FunEffectsConfetti",
	"FunEffectsSnow",
	"FunEffectsLeaves",
	"FunEffectsBirthday",
	"FunEffectsFireworks",
	"FunEffectsVernalEquinox",
	"FunEffectsSummerSolstice",
	"FunEffectsWinterSolstice",
}

// renderDashboardForFunEffects executes the dashboard template with
// the fun-effects flags set from the map: a key that is present and
// true renders "true", every other flag renders "false".
//
// The other dashboard sections gracefully degrade to "no data" when
// their inputs are missing, which is exactly what we want for an
// isolated test of the fun-effects plumbing.
func renderDashboardForFunEffects(t *testing.T, flags map[string]bool) string {
	t.Helper()

	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	data := map[string]any{
		"User":     map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":  false,
		"Template": "dashboard",
	}
	for _, key := range funEffectsFlags {
		data[key] = flags[key]
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))
	return w.Body.String()
}

// TestDashboard_FunEffects_ConfigDivAndScripts pins that when
// FunEffectsConfetti or FunEffectsSnow is true, the dashboard HTML
// contains:
//
//   - the canvas-confetti.browser.min.js script tag,
//   - the fun-effects.js script tag,
//   - the #fun-effects-config div with the matching data-confetti
//     and data-snow attributes.
//
// This is the contract fun-effects.js reads at runtime; if any
// of these go missing, the effect silently no-ops in the browser.
func TestDashboard_FunEffects_ConfigDivAndScripts(t *testing.T) {
	body := renderDashboardForFunEffects(t, map[string]bool{
		"FunEffectsConfetti": true,
		"FunEffectsSnow":     true,
		"FunEffectsLeaves":   true,
	})

	assert.Contains(t, body, `src="/static/js/canvas-confetti.browser.min.js"`,
		"the vendored canvas-confetti bundle must be loaded on the dashboard when fun effects are enabled")
	assert.Contains(t, body, `src="/static/js/fun-effects.js"`,
		"the fun-effects wrapper must be loaded on the dashboard when fun effects are enabled")
	assert.Contains(t, body, `id="fun-effects-config"`,
		"the hidden config div must be present so fun-effects.js can read the flags")
	assert.Contains(t, body, `data-confetti="true"`,
		"data-confetti must be true when FunEffectsConfetti=true")
	assert.Contains(t, body, `data-snow="true"`,
		"data-snow must be true when FunEffectsSnow=true")
	assert.Contains(t, body, `data-leaves="true"`,
		"data-leaves must be true when FunEffectsLeaves=true")
}

// TestDashboard_FunEffects_FalseFlagsRenderFalse pins the negative
// case: when all flags are false, the config div carries false
// and the scripts are still loaded. The script tags ship
// unconditionally because the disabled-effect path is data-driven,
// not script-loading-driven — saves a round-trip and keeps the
// CSP simple.
func TestDashboard_FunEffects_FalseFlagsRenderFalse(t *testing.T) {
	body := renderDashboardForFunEffects(t, map[string]bool{})

	assert.Contains(t, body, `data-confetti="false"`,
		"data-confetti must be false when FunEffectsConfetti=false")
	assert.Contains(t, body, `data-snow="false"`,
		"data-snow must be false when FunEffectsSnow=false")
	assert.Contains(t, body, `data-leaves="false"`,
		"data-leaves must be false when FunEffectsLeaves=false")
	assert.Contains(t, body, `data-birthday-confetti="false"`,
		"data-birthday-confetti must be false when FunEffectsBirthday=false")
	// The script tags still load even when all flags are false
	// — fun-effects.js no-ops on data-X="false". This avoids
	// the page re-fetching the vendored bundle on the rare day
	// the gate flips.
	assert.Contains(t, body, `src="/static/js/canvas-confetti.browser.min.js"`,
		"the vendored canvas-confetti bundle is loaded unconditionally; fun-effects.js no-ops on disabled flags")
	assert.Contains(t, body, `src="/static/js/fun-effects.js"`,
		"the fun-effects wrapper is loaded unconditionally; fun-effects.js no-ops on disabled flags")
}

// TestDashboard_FunEffects_OnlyConfettiTrue pins the partial case:
// confetti fires (today is a full-team business day) but it is
// not December and not the equinox, so only data-confetti is
// true. The other attributes stay false.
func TestDashboard_FunEffects_OnlyConfettiTrue(t *testing.T) {
	body := renderDashboardForFunEffects(t, map[string]bool{"FunEffectsConfetti": true})

	assert.Contains(t, body, `data-confetti="true"`)
	assert.Contains(t, body, `data-snow="false"`)
	assert.Contains(t, body, `data-leaves="false"`)
}

// TestDashboard_FunEffects_OnlySnowTrue pins the December case:
// it is December and today is not a full-team day, so only
// data-snow is true. fun-effects.js will run the snow storm but
// skip the confetti burst.
func TestDashboard_FunEffects_OnlySnowTrue(t *testing.T) {
	body := renderDashboardForFunEffects(t, map[string]bool{"FunEffectsSnow": true})

	assert.Contains(t, body, `data-confetti="false"`)
	assert.Contains(t, body, `data-snow="true"`)
	assert.Contains(t, body, `data-leaves="false"`)
}

// TestDashboard_FunEffects_OnlyLeavesTrue pins the equinox case:
// today is Sept 23 with the full team on-site, but confetti's
// gates aren't all true (the test renders only one flag at a
// time). The leaves attribute is the one under test.
func TestDashboard_FunEffects_OnlyLeavesTrue(t *testing.T) {
	body := renderDashboardForFunEffects(t, map[string]bool{"FunEffectsLeaves": true})

	assert.Contains(t, body, `data-confetti="false"`)
	assert.Contains(t, body, `data-snow="false"`)
	assert.Contains(t, body, `data-leaves="true"`)
	assert.Contains(t, body, `data-birthday-confetti="false"`)
}

// TestDashboard_FunEffects_OnlyBirthdayTrue pins the
// birthday-only path (#60 follow-up): a member has a birthday
// today, but it's not a full-team day, it's not December, and
// it's not the equinox — so only the birthday blast should
// fire. The other three attributes stay false.
func TestDashboard_FunEffects_OnlyBirthdayTrue(t *testing.T) {
	body := renderDashboardForFunEffects(t, map[string]bool{"FunEffectsBirthday": true})

	assert.Contains(t, body, `data-confetti="false"`)
	assert.Contains(t, body, `data-snow="false"`)
	assert.Contains(t, body, `data-leaves="false"`)
	assert.Contains(t, body, `data-birthday-confetti="true"`,
		"data-birthday-confetti must be true when FunEffectsBirthday=true")
}

// TestDashboard_FunEffects_BirthdayAndFullTeamTrue pins the
// combined positive case: a birthday on a full-team business
// day fires both bursts. Two independent celebrations on the
// same day — the user gets confetti from the bottom (full
// team) AND a top-corner cake-and-heart burst (birthday).
// The two recipes use different origins, so visually they
// don't overlap.
func TestDashboard_FunEffects_BirthdayAndFullTeamTrue(t *testing.T) {
	body := renderDashboardForFunEffects(t, map[string]bool{
		"FunEffectsConfetti": true,
		"FunEffectsBirthday": true,
	})

	assert.Contains(t, body, `data-confetti="true"`)
	assert.Contains(t, body, `data-birthday-confetti="true"`)
}

// TestDashboard_FunEffects_FireworksOnNewYearsEve pins the flag the
// JS reads: the attribute is on the config div, and it is true when
// the dashboard says so.
func TestDashboard_FunEffects_FireworksOnNewYearsEve(t *testing.T) {
	body := renderDashboardForFunEffects(t, map[string]bool{"FunEffectsFireworks": true})

	assert.Contains(t, body, `data-fireworks="true"`,
		"data-fireworks must be true when FunEffectsFireworks=true")
}

// TestDashboard_FunEffects_FireworksOff pins the negative case: the
// attribute is always on the div, so the JS reads a flag rather than
// a missing attribute.
func TestDashboard_FunEffects_FireworksOff(t *testing.T) {
	body := renderDashboardForFunEffects(t, map[string]bool{})

	assert.Contains(t, body, `data-fireworks="false"`,
		"data-fireworks must be false when FunEffectsFireworks=false")
}

// TestDashboard_FunEffects_SeasonalMarkers pins the three seasonal
// markers' attributes: each is on the config div, and each is true
// when the dashboard says so.
//
// The three markers are independent, so a day can fire one of them
// and no other.
func TestDashboard_FunEffects_SeasonalMarkers(t *testing.T) {
	body := renderDashboardForFunEffects(t, map[string]bool{
		"FunEffectsVernalEquinox":  true,
		"FunEffectsSummerSolstice": true,
		"FunEffectsWinterSolstice": true,
	})

	assert.Contains(t, body, `data-vernal-equinox="true"`,
		"data-vernal-equinox must be true when FunEffectsVernalEquinox=true")
	assert.Contains(t, body, `data-summer-solstice="true"`,
		"data-summer-solstice must be true when FunEffectsSummerSolstice=true")
	assert.Contains(t, body, `data-winter-solstice="true"`,
		"data-winter-solstice must be true when FunEffectsWinterSolstice=true")
}

// TestDashboard_FunEffects_SeasonalMarkersOff pins the negative case:
// the attributes are always on the div, so the JS reads a flag rather
// than a missing attribute.
func TestDashboard_FunEffects_SeasonalMarkersOff(t *testing.T) {
	body := renderDashboardForFunEffects(t, map[string]bool{})

	assert.Contains(t, body, `data-vernal-equinox="false"`,
		"data-vernal-equinox must be false when FunEffectsVernalEquinox=false")
	assert.Contains(t, body, `data-summer-solstice="false"`,
		"data-summer-solstice must be false when FunEffectsSummerSolstice=false")
	assert.Contains(t, body, `data-winter-solstice="false"`,
		"data-winter-solstice must be false when FunEffectsWinterSolstice=false")
}

// TestDashboard_FunEffects_HiddenDivIsAriaHidden pins the
// accessibility guard: the config div is screen-reader-skipped
// (aria-hidden=true) because it carries no readable text — only
// data attributes consumed by JS. A screen reader should never
// announce it.
func TestDashboard_FunEffects_HiddenDivIsAriaHidden(t *testing.T) {
	body := renderDashboardForFunEffects(t, map[string]bool{
		"FunEffectsConfetti": true,
		"FunEffectsSnow":     true,
		"FunEffectsLeaves":   true,
	})

	assert.Contains(t, body, `aria-hidden="true"`,
		"the fun-effects config div must be hidden from screen readers")
	assert.Contains(t, body, `style="display:none"`,
		"the fun-effects config div must be visually hidden")
}
