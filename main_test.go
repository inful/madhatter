package main

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTimezoneDatabaseIsEmbedded pins that the zone database travels
// with the binary.
//
// The published container image installs no tzdata package, so
// without the embedded copy (import _ "time/tzdata" in main.go)
// time.LoadLocation fails for every zone and the meetings calendar
// falls back to UTC — the 09:00 Oslo morning meeting lands at 10:00,
// silently.
func TestTimezoneDatabaseIsEmbedded(t *testing.T) {
	// The dependency list is the build graph: the embedded package is
	// in it exactly when the import is there.
	//nolint:gosec // G204: the argument is a literal.
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".").Output()
	require.NoError(t, err)
	deps := strings.Split(string(out), "\n")
	require.True(t, slices.Contains(deps, "time/tzdata"),
		"the binary must carry the zone database (time/tzdata)")

	// And the zone the meetings calendar uses by default must load.
	loc, err := time.LoadLocation("Europe/Oslo")
	require.NoError(t, err)
	assert.Equal(t, "Europe/Oslo", loc.String())
}
