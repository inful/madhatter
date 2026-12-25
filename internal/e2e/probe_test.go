//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// probeSource reads the interface audit's probe.
func probeSource(t *testing.T) string {
	t.Helper()
	probe, err := os.ReadFile(filepath.Join("..", "..", ".claude", "skills", "ui-audit", "scripts", "probe.js"))
	require.NoError(t, err)
	return string(probe)
}

// probeResult is what the probe returns.
type probeResult struct {
	URL      string `json:"url"`
	Viewport struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"viewport"`
	Summary struct {
		TextNodes      int     `json:"textNodes"`
		WorstContrast  float64 `json:"worstContrast"`
		SmallestTextPx float64 `json:"smallestTextPx"`
		SideScroll     bool    `json:"sideScroll"`
	} `json:"summary"`
	Failures struct {
		Contrast []struct {
			Text  string  `json:"text"`
			Cls   string  `json:"cls"`
			Fg    string  `json:"fg"`
			Bg    string  `json:"bg"`
			Ratio float64 `json:"ratio"`
			Need  float64 `json:"need"`
		} `json:"contrast"`
		SmallText []struct {
			Text     string  `json:"text"`
			Cls      string  `json:"cls"`
			FontSize float64 `json:"fontSize"`
		} `json:"smallText"`
		OverflowViewport []struct {
			Tag  string `json:"tag"`
			Text string `json:"text"`
			Over int    `json:"over"`
		} `json:"overflowViewport"`
		OverflowCard []struct {
			Tag  string `json:"tag"`
			Text string `json:"text"`
			Over int    `json:"over"`
		} `json:"overflowCard"`
	} `json:"failures"`
}

// runProbe loads the probe page, injects the given markup and runs
// the probe over it.
func runProbe(t *testing.T, markup string, viewport [2]int) probeResult {
	t.Helper()
	ctx, cancel := harness.browserContext(t)
	t.Cleanup(cancel)

	if err := chromedp.Run(
		ctx,
		chromedp.EmulateViewport(int64(viewport[0]), int64(viewport[1])),
		chromedp.Navigate(harness.BaseURL+"/help"),
		chromedp.WaitReady(`body`, chromedp.ByQuery),
		chromedp.Evaluate(markup, nil),
	); err != nil {
		t.Fatalf("prepare the page: %v", err)
	}

	var out probeResult
	if err := chromedp.Run(ctx, chromedp.Evaluate(probeSource(t), &out)); err != nil {
		t.Fatalf("run the probe: %v", err)
	}
	return out
}

// TestProbe_FindsWhatItShould proves the probe reports the two
// things it is there to report: text that cannot be read against
// its background, and text too small to read.
//
// The page is /help, which needs no session. That matters: the
// auth callback's rate limiter allows ten logins a minute and the
// suite already spends seventeen, so a test that logged in would
// fail on a 429 rather than on a defect. It is /help and not /login
// because the login page lays its body out as a flex row, which
// shrinks an injected wide element instead of letting it widen the
// page — and the widening is what the overflow check is about.
func TestProbe_FindsWhatItShould(t *testing.T) {
	out := runProbe(t, `(() => {
		const bad = document.createElement('div');
		bad.innerHTML = '<span style="color:#bbbbbb;background:#ffffff;font-size:16px">bad</span>' +
			'<span style="color:#333333;background:#ffffff;font-size:9px">small</span>';
		document.body.appendChild(bad);
	})()`, [2]int{1280, 900})

	assert.Positive(t, out.Summary.TextNodes, "the probe must count the text it looked at")
	assert.Less(t, out.Summary.WorstContrast, 4.5,
		"the deliberately unreadable text must be the worst on the page")
	assert.Less(t, out.Summary.SmallestTextPx, 12.0,
		"the deliberately tiny text must be the smallest on the page")

	found := false
	for _, c := range out.Failures.Contrast {
		if c.Text == "bad" {
			found = true
			assert.Equal(t, 4.5, c.Need)
			assert.Less(t, c.Ratio, 4.5)
		}
	}
	assert.True(t, found, "the probe must report the unreadable span")

	found = false
	for _, s := range out.Failures.SmallText {
		if s.Text == "small" {
			found = true
			assert.Equal(t, 9.0, s.FontSize)
		}
	}
	assert.True(t, found, "the probe must report the too-small span")
}

// TestProbe_SeesAPhoneThatOverflows pins the probe's overflow check.
//
// window.innerWidth grows to the document's scroll width when a page
// is wider than the window, so measuring against it says a page that
// overflows by forty pixels does not. The viewport is the layout
// width — document.documentElement.clientWidth — and the probe has to
// measure against that.
func TestProbe_SeesAPhoneThatOverflows(t *testing.T) {
	out := runProbe(t, `(() => {
		const wide = document.createElement('div');
		wide.style.width = '900px';
		wide.style.height = '20px';
		wide.textContent = 'wider than the phone';
		document.body.appendChild(wide);
	})()`, [2]int{375, 780})

	assert.Equal(t, 375, out.Viewport.Width,
		"the probe must report the width it measured, not the content width")
	assert.True(t, out.Summary.SideScroll,
		"the page must be reported as scrolling sideways")
	assert.NotEmpty(t, out.Failures.OverflowViewport,
		"the probe must report the content that reaches past the window")
}

// TestProbe_SeparatesACardOverflowFromAScrollableStrip pins the
// card-overflow check.
//
// The app's two widest surfaces — the schedule matrix and the leave
// chart — are deliberately scrollable strips inside a card. Their
// contents reach past the card's edge, which is what a scroll
// container is for. Reporting them buried the real finding under
// forty-six false ones.
func TestProbe_SeparatesACardOverflowFromAScrollableStrip(t *testing.T) {
	out := runProbe(t, `(() => {
		const card = document.createElement('div');
		card.className = 'card';
		card.innerHTML =
			'<div style="overflow-x:auto;width:200px">' +
			'<span style="display:inline-block;width:900px">in a scroll strip</span></div>' +
			'<span style="display:inline-block;width:900px">over the card edge</span>';
		document.body.appendChild(card);
	})()`, [2]int{375, 780})

	var overCard, inStrip bool
	for _, o := range out.Failures.OverflowCard {
		switch o.Text {
		case "over the card edge":
			overCard = true
		case "in a scroll strip":
			inStrip = true
		}
	}
	assert.True(t, overCard, "content that reaches past its card must be reported")
	assert.False(t, inStrip,
		"content inside a scroll container is not an overflow — it is what the scroll container is for")
}

// TestProbe_ReportsTheBackgroundItMeasured pins the contrast
// report's background.
//
// Over a gradient the probe takes the worst of the stops, so the
// background it quotes has to be the one it measured against. Quoting
// another stop makes the finding contradict itself: the reader
// recomputes the ratio from the colours and gets a different number.
func TestProbe_ReportsTheBackgroundItMeasured(t *testing.T) {
	out := runProbe(t, `(() => {
		const el = document.createElement('span');
		el.style.color = '#808080';
		el.style.background = 'linear-gradient(to right, #000000, #ffffff)';
		el.style.fontSize = '16px';
		el.textContent = 'over a gradient';
		document.body.appendChild(el);
	})()`, [2]int{1280, 900})

	for _, c := range out.Failures.Contrast {
		if c.Text != "over a gradient" {
			continue
		}
		// #808080 on white is the worst of the two stops, so the
		// background quoted has to be the white one.
		assert.Equal(t, "rgb(255, 255, 255)", c.Bg,
			"the quoted background must be the one the ratio was measured against")
		return
	}
	t.Error("the probe must report the gradient-backed text")
}

// TestProbe_MeasuresTextThatCarriesAnIcon pins the probe's text
// leaves.
//
// A label with an icon in it — a nav item, a badge, a button — has
// element children, so it was skipped whole: neither its text nor its
// size was measured. On the leave requests page that was eighty-two
// elements, including every navigation label.
func TestProbe_MeasuresTextThatCarriesAnIcon(t *testing.T) {
	out := runProbe(t, `(() => {
		const el = document.createElement('span');
		el.style.fontSize = '9px';
		el.innerHTML = 'Label with an icon <i class="fas fa-home"></i>';
		document.body.appendChild(el);
	})()`, [2]int{1280, 900})

	found := false
	for _, s := range out.Failures.SmallText {
		if len(s.Text) > 0 && s.Text[:5] == "Label" {
			found = true
			assert.Equal(t, 9.0, s.FontSize)
		}
	}
	assert.True(t, found, "the probe must measure text that shares its element with an icon")
}
