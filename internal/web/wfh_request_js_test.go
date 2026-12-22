package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWFHRequestJS_CountsTheLastDayOfThePeriod pins the quota
// banner's last-day rule.
//
// A quota period ends on periodEnd — the bounds are inclusive
// (ComputePeriodBounds returns start + PeriodDays - 1). The banner
// that covers the next period compared with `>`, so the last day of
// that period matched neither banner: no banner was shown, and the
// submit button kept the state it had for another date.
func TestWFHRequestJS_CountsTheLastDayOfThePeriod(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("assets", "js", "wfh-request.js"))
	require.NoError(t, err)
	js := string(body)

	require.Contains(t, js, "nextPeriod.dataset.periodEnd >= date",
		"the next period's last day belongs to the next period")
	assert.NotContains(t, js, "nextPeriod.dataset.periodEnd > date",
		"a strict comparison drops the last day of the period")
	assert.Contains(t, js, "todayPeriod.dataset.periodEnd >= date",
		"the current period's last day belongs to the current period")
}

// TestWFHRequestJS_PeriodBannerExists guards the file the test above
// reads: a moved or renamed asset would make the assertion above
// pass for the wrong reason.
func TestWFHRequestJS_PeriodBannerExists(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("assets", "js", "wfh-request.js"))
	require.NoError(t, err)
	assert.True(t, strings.Contains(string(body), "bannerFor"),
		"the quota banner helper must stay in this file")
}
