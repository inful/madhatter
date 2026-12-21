//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/require"
)

// TestBrowserError_ReachesTheErrorTracker pins the whole path: a
// JavaScript error in the page is posted to the app, which forwards
// it to the error tracker.
//
// The page's script is the only part of this that no Go test can
// reach — the handler and the tracker side are covered by unit
// tests — so the browser suite is where it is proved.
func TestBrowserError_ReachesTheErrorTracker(t *testing.T) {
	ctx, cancel := harness.browserContext(t)
	defer cancel()

	harness.loginAsFakeAdmin(t, ctx)

	if err := chromedp.Run(
		ctx,
		chromedp.Navigate(harness.BaseURL+"/"),
		chromedp.WaitReady(`body`, chromedp.ByQuery),
	); err != nil {
		t.Fatalf("navigate to /: %v", err)
	}

	// An uncaught error in the page. The throw is deferred to a
	// timer so the evaluation itself returns: the failure has to
	// escape the script, which is what fires the window's error
	// event the page listens for.
	if err := chromedp.Run(
		ctx,
		chromedp.Evaluate(`setTimeout(function () { throw new Error('e2e browser failure'); }, 0)`, nil),
	); err != nil {
		t.Fatalf("throw in the page: %v", err)
	}

	// The report travels through the browser, the app and the
	// tracker, so it takes a moment.
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		for _, envelope := range harness.tracker.Received() {
			if strings.Contains(envelope, "e2e browser failure") {
				require.Contains(t, envelope, "frontend",
					"the event must say it came from the browser")
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the browser's failure never reached the error tracker")
}
