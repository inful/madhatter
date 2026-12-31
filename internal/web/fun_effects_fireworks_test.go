package web

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestFireworksJS_TheShowIsConfigured pins the show's shape from the
// vendored JS source: a burst every 400 ms for 8 seconds, the
// reduced-motion guard, and the flag in the "library not available"
// warning.
//
// The source is read rather than executed: the house does the same
// for the birthday burst's schedule (see
// internal/web/fun_effects_birthday_test.go), and a browser is not
// available to the test suite.
func TestFireworksJS_TheShowIsConfigured(t *testing.T) {
	src := readFunEffectsJS(t)

	assert.Contains(t, src, "FIREWORK_INTERVAL_MS = 400",
		"the show fires a burst every 400 ms")
	assert.Contains(t, src, "FIREWORK_SHOW_MS = 8000",
		"the show runs for eight seconds")
	assert.Contains(t, src, "function fireNewYearFireworks(",
		"the show must have its own function")
	assert.Contains(t, src, "wantFireworks && !prefersReducedMotion()",
		"the OS reduced-motion preference must silence the show")
	assert.Contains(t, src,
		"wantConfetti || wantSnow || wantLeaves || wantBirthday || wantFireworks",
		"the missing-library warning must name the new flag")
	assert.Equal(t, 1, strings.Count(src, "fireNewYearFireworks();"),
		"the show must be fired from one place, once per page load")
}
