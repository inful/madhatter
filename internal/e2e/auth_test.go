//go:build e2e

package e2e

import (
	"testing"

	"github.com/chromedp/chromedp"
)

// TestLogin_AndDashboardRender is the smallest useful end-to-end
// check: after the --development fake-login, the dashboard page
// loads and renders the HAT banner area. If this breaks, every
// authenticated test below breaks too, so it doubles as the
// harness's first smoke test.
//
// On failure: the dashboard is the entry point for every
// authenticated flow. A regression in the /login chain, the
// session cookie, or the chi router mount of / breaks here.
func TestLogin_AndDashboardRender(t *testing.T) {
	ctx, cancel := harness.browserContext(t)
	defer cancel()

	harness.loginAsFakeAdmin(t, ctx)

	var title string
	var currentURL string
	var bodyHasHATMarker bool
	if err := chromedp.Run(
		ctx,
		chromedp.WaitVisible(`body`, chromedp.ByQuery),
		chromedp.Title(&title),
		chromedp.Evaluate(`window.location.href`, &currentURL),
		chromedp.Evaluate(
			// The status card header reads "Today" on a business day,
			// "Weekend" on Sat/Sun, and "Holiday: <name>" on a holiday.
			// Any of those is a successful landing render — the page
			// has loaded and the dashboard chrome is in place.
			`document.body.innerText.indexOf('Today') !== -1 || `+
				`document.body.innerText.indexOf('Weekend') !== -1 || `+
				`document.body.innerText.indexOf('Holiday') !== -1 || `+
				`document.body.innerText.indexOf('No team members found') !== -1`,
			&bodyHasHATMarker,
		),
	); err != nil {
		t.Fatalf("dashboard post-login render failed (title=%q): %v", title, err)
	}

	// All currently-rendered dashboards include one of: "Today"
	// (business day), "Weekend", "Holiday: <name>", or the
	// no-team-members flash. Any of those is a successful landing
	// render.
	if !bodyHasHATMarker {
		var bodyText string
		_ = chromedp.Evaluate(`document.body.innerText`, &bodyText)
		t.Errorf("dashboard body did not contain the expected "+
			"'Today' / 'Weekend' / 'Holiday' / 'No team members' marker; "+
			"url=%s title=%q first-300-chars-of-body=%q",
			currentURL, title, truncate(bodyText, 300))
	}
}

// ----- context helpers used across the e2e suite -----

// truncate keeps any *testing.T message bounded.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
