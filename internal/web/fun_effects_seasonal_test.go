package web

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestSeasonalMarkersJS_TheStormsAreConfigured pins the three
// seasonal storms' shape from the vendored JS source: one shared
// helper, three recipes, the reduced-motion guard on each, and the
// flags in the "library not available" warning.
//
// The source is read rather than executed: the house does the same
// for the birthday burst's schedule (see
// internal/web/fun_effects_birthday_test.go) and the fireworks show
// (see internal/web/fun_effects_fireworks_test.go), and a browser is
// not available to the test suite.
func TestSeasonalMarkersJS_TheStormsAreConfigured(t *testing.T) {
	src := readFunEffectsJS(t)

	assert.Contains(t, src, "function stormEmojiParticles(",
		"the three markers must share one storm helper")
	assert.Equal(t, 3, strings.Count(src, "stormEmojiParticles(shapes, ["),
		"the three recipes must call the shared helper")

	for _, fn := range []string{
		"function startVernalEquinox(",
		"function startSummerSolstice(",
		"function startWinterSolstice(",
	} {
		assert.Contains(t, src, fn, "each marker needs its own recipe")
	}

	assert.Contains(t, src, "wantVernalEquinox && !prefersReducedMotion()",
		"the OS reduced-motion preference must silence the vernal storm")
	assert.Contains(t, src, "wantSummerSolstice && !prefersReducedMotion()",
		"the OS reduced-motion preference must silence the summer solstice storm")
	assert.Contains(t, src, "wantWinterSolstice && !prefersReducedMotion()",
		"the OS reduced-motion preference must silence the winter solstice storm")

	assert.Contains(t, src, "wantVernalEquinox || wantSummerSolstice || wantWinterSolstice",
		"the missing-library warning must name the new flags")

	assert.Contains(t, src, "SEASONAL_STORM_MS = 20000",
		"the storms run for twenty seconds")
	assert.Contains(t, src, "bakeEmojiShapes(",
		"the emoji must be baked with the helper that drops a shape whose emoji font is missing")
	assert.Contains(t, src, "safeShapeFromText(",
		"the emoji must go through the safe baking helper, not shapeFromText directly")
}

// TestSeasonalMarkersJS_TheRisingStormsRise pins the direction: the
// vernal equinox and the summer solstice rise, and the winter solstice
// falls.
//
// The gravity's sign is what decides it — the library adds the
// gravity to the particle's position on every frame, so a negative
// gravity lifts the particle. The rising storms start at the bottom
// of the page, the falling one above the viewport.
func TestSeasonalMarkersJS_TheRisingStormsRise(t *testing.T) {
	src := readFunEffectsJS(t)

	assert.Contains(t, src, "gravity: [-0.6, -0.3]",
		"the rising storms must carry a negative gravity")
	assert.Contains(t, src, "gravity: [0.4, 0.7]",
		"the winter solstice must fall")
	assert.Equal(t, 2, strings.Count(src, "originY: 0.9"),
		"the two rising storms must start at the bottom of the page")
	assert.Contains(t, src, "originY: -0.1",
		"the falling storm must start above the viewport")
}
