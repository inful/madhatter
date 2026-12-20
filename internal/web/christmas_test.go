package web

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestIsChristmasSeason pins the festive window: 18 December
// through 24 December, inclusive. Both bounds are pinned
// explicitly because they are the two boundaries most likely to
// drift — the theme must start seven days before Christmas Day and
// switch off again on the 25th.
func TestIsChristmasSeason(t *testing.T) {
	tests := []struct {
		name string
		date time.Time
		want bool
	}{
		{"FirstDay", time.Date(2026, time.December, 18, 0, 0, 0, 0, time.UTC), true},
		{"MidWindow", time.Date(2026, time.December, 20, 12, 0, 0, 0, time.UTC), true},
		{"LastDay", time.Date(2026, time.December, 24, 23, 59, 0, 0, time.UTC), true},
		{"DayAfterWindow", time.Date(2026, time.December, 25, 0, 0, 0, 0, time.UTC), false},
		{"DayBeforeWindow", time.Date(2026, time.December, 17, 0, 0, 0, 0, time.UTC), false},
		{"January", time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isChristmasSeason(tt.date))
		})
	}
}

// renderBaseForChristmas renders the base template against the
// given page date and returns the HTML. The base template is what
// carries the festive body class and the greeting banner, so it
// is the only template the theme test needs. The gate is resolved
// when parseTemplates runs, so an env var set by the caller is
// picked up by the render.
func renderBaseForChristmas(t *testing.T, day string) string {
	t.Helper()

	tmpl, err := parseTemplates()
	require.NoError(t, err)

	var buf bytes.Buffer
	require.NoError(t, tmpl.Template.ExecuteTemplate(&buf, "base", map[string]any{"Today": day}))
	return buf.String()
}

// bodyClassOf returns the class attribute of the rendered <body>
// tag. The festive class is also named in the theme's CSS rules,
// so asserting on the whole document would match the stylesheet
// rather than the element.
func bodyClassOf(t *testing.T, body string) string {
	t.Helper()

	start := strings.Index(body, "<body ")
	require.NotEqual(t, -1, start, "rendered page must contain a <body> tag")

	tag := body[start:]
	end := strings.Index(tag, ">")
	require.NotEqual(t, -1, end, "the <body> tag must be closed")
	tag = tag[:end]

	classStart := strings.Index(tag, `class="`)
	require.NotEqual(t, -1, classStart, "the <body> tag must carry a class attribute")

	rest := tag[classStart+len(`class="`):]
	classEnd := strings.Index(rest, `"`)
	require.NotEqual(t, -1, classEnd, "the class attribute must be closed")

	return rest[:classEnd]
}

// TestChristmasTheme_RendersInsideSeason pins the positive case:
// on a day inside the festive window the page carries the
// .is-christmas body class and the greeting banner.
func TestChristmasTheme_RendersInsideSeason(t *testing.T) {
	body := renderBaseForChristmas(t, "2026-12-18")

	assert.Contains(t, bodyClassOf(t, body), "is-christmas",
		"the body must carry the festive class inside the season")
	assert.Contains(t, body, "xmas-banner",
		"the greeting banner must render inside the season")
	assert.Contains(t, body, "Merry Christmas!",
		"the greeting banner must carry the festive copy")
}

// TestChristmasTheme_AbsentOutsideSeason pins the negative case:
// outside the window the page keeps the standard theme and shows
// no banner. The body class is checked on the element (not the
// whole document) because the CSS rules name the class all year
// round.
func TestChristmasTheme_AbsentOutsideSeason(t *testing.T) {
	for _, day := range []string{"2026-12-17", "2026-12-25", "2027-01-01"} {
		body := renderBaseForChristmas(t, day)

		assert.NotContains(t, bodyClassOf(t, body), "is-christmas",
			"the body must not carry the festive class on %s", day)
		assert.NotContains(t, body, "Merry Christmas!",
			"the greeting banner must not render on %s", day)
	}
}

// TestChristmasTheme_EnvGate pins the operator kill-switch:
// with CHRISTMAS_THEME_ENABLED=false the theme is off even in the
// middle of the window.
//
// The positive case matters as much as the negative one: the window
// alone must not decide the outcome, or the negative case would pass
// on a date outside the window and prove nothing. Both cases render
// the same day inside the window.
func TestChristmasTheme_EnvGate(t *testing.T) {
	t.Run("the gate off switches the theme off inside the window", func(t *testing.T) {
		t.Setenv("CHRISTMAS_THEME_ENABLED", "false")

		body := renderBaseForChristmas(t, "2026-12-20")

		assert.NotContains(t, bodyClassOf(t, body), "is-christmas",
			"the operator gate must switch the festive class off")
		assert.NotContains(t, body, "Merry Christmas!",
			"the operator gate must switch the greeting banner off")
	})

	t.Run("the gate on leaves the theme on inside the window", func(t *testing.T) {
		body := renderBaseForChristmas(t, "2026-12-20")

		assert.Contains(t, bodyClassOf(t, body), "is-christmas",
			"the theme must be on inside the window when the gate is on")
		assert.Contains(t, body, "Merry Christmas!",
			"the greeting banner must render inside the window when the gate is on")
	})
}

// TestChristmasTheme_UnparseableDateFallsBackToServerClock pins
// the fallback: a page that renders no usable date still gets the
// right season from the server clock rather than erroring out.
//
// The clock is pinned inside the festive window: the fallback reads
// the real clock, so without the pin this test only passes between
// 18 and 24 December and fails on every other day of the year.
func TestChristmasTheme_UnparseableDateFallsBackToServerClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		testutil.PinClock(t, time.Date(2026, 12, 18, 9, 0, 0, 0, time.Local))

		tmpl, err := parseTemplates()
		require.NoError(t, err)

		var buf bytes.Buffer
		require.NoError(t, tmpl.Template.ExecuteTemplate(&buf, "base", map[string]any{"Today": "not-a-date"}))
		body := buf.String()

		assert.Contains(t, body, "is-christmas",
			"an unparseable date must fall back to the server clock, not disable the theme")
	})
}

// TestChristmasTheme_SantaHatRulePresent pins the festive hat.
// FontAwesome Free ships no Santa-hat glyph, so the fa-hat-wizard
// ::before pseudo-element is replaced by an inline SVG of one. The
// rule lives in the base stylesheet's festive block, so it reaches
// every page — but only applies while the body carries the
// .is-christmas class.
//
// The rule moved out of the base template's inline <style> block
// into /static/css/base.css, so the test reads the stylesheet
// instead of the rendered page.
func TestChristmasTheme_SantaHatRulePresent(t *testing.T) {
	body := renderBaseForChristmas(t, "2026-12-18")

	assert.Contains(t, body, "/static/css/base.css",
		"the base template must link the stylesheet that carries the festive rules")

	css, err := os.ReadFile(filepath.Join("assets", "css", "base.css"))
	require.NoError(t, err)

	assert.Contains(t, string(css), "body.is-christmas .fa-hat-wizard::before",
		"the festive CSS must swap the top hat for a Santa hat")
	assert.Contains(t, string(css), "data:image/svg+xml",
		"the Santa hat must be an inline SVG — FontAwesome has no Santa-hat glyph")
}
