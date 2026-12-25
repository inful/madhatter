package web

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// skillPath is where the interface audit skill lives, relative to
// this package. The skill is a dot-directory, so the Go tool ignores
// it — it is read as a file, never imported.
const skillPath = "../../.claude/skills/ui-audit/SKILL.md"

// skillRouteRow matches a row of the skill's page table: the route
// in the first cell, the description in the second.
var skillRouteRow = regexp.MustCompile("(?m)^\\|\\s*`(/[^`]+)`")

// registeredRoute matches a route registration in routes.go. The
// receiver is left out: some routes are registered through a
// middleware chain (h.router.With(...).HandleFunc("/help", ...)).
var registeredRoute = regexp.MustCompile(`\.(?:Get|Post|HandleFunc)\("(/[^"]*)"`)

// TestUISkillListsOnlyRealRoutes pins the skill's page list against
// the routes the app serves.
//
// A route the skill lists that the app does not serve is a page the
// audit would look for and not find, and the audit would not notice
// it was missing. The skill's map step tells the reader to add any
// route they find that is not on the list; this test catches the
// other direction.
func TestUISkillListsOnlyRealRoutes(t *testing.T) {
	skill, err := os.ReadFile(filepath.Clean(skillPath))
	require.NoError(t, err)

	routes, err := os.ReadFile("routes.go")
	require.NoError(t, err)

	served := map[string]bool{}
	for _, match := range registeredRoute.FindAllStringSubmatch(string(routes), -1) {
		served[match[1]] = true
	}
	require.NotEmpty(t, served, "no routes found in routes.go")

	listed := skillRouteRow.FindAllStringSubmatch(string(skill), -1)
	require.NotEmpty(t, listed, "the skill must list the pages it audits")

	for _, match := range listed {
		route := match[1]
		assert.Containsf(t, served, route,
			"the skill lists %s, which the app does not serve", route)
	}
}
