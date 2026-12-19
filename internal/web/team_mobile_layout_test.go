package web

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTeamPage_StacksTheAccountRowsOnNarrowScreens pins the mobile
// layout of the account rows. The rows are two columns — the name
// and the actions — and the actions are a fixed row of buttons, so
// side by side they are wider than a phone and the page scrolls
// sideways. The rows stack below 768px and the buttons wrap.
//
// The rule is asserted in the template source: there is no headless
// browser in the test suite, and the rule is the surface that
// misbehaved.
func TestTeamPage_StacksTheAccountRowsOnNarrowScreens(t *testing.T) {
	const template = "templates/team.html"
	contents, err := os.ReadFile(template)
	require.NoError(t, err, "reading %s", template)

	body := string(contents)
	assert.Contains(t, body, "@media (max-width: 768px)",
		"%s must have a narrow-screen rule", template)
	assert.Contains(t, body, ".member-card .columns {",
		"%s must stack the account rows on a narrow screen", template)
	assert.Contains(t, body, "flex-wrap: wrap",
		"%s must let the action buttons wrap", template)
}
