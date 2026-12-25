package web

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The visual audit found a palette that did not clear WCAG AA:
// Bulma's turquoise primary button under white text is 1.95:1, its
// grey is 4.29:1 at best, and the dashboard's HAT banner painted a
// user's name in dark grey on a mid-tone purple gradient at 1.88:1.
//
// These tests read the colors back out of the stylesheets and
// compute the contrast ratios, so a color that is changed later
// cannot quietly fall back under the threshold. They read the CSS
// rather than repeating the values in Go: a hard-coded color on
// both sides of an assertion would pass whatever the stylesheet
// said.

// cssRule returns the declarations of the first rule whose selector
// list mentions selector.
func cssRule(t *testing.T, css, selector string) string {
	t.Helper()

	for chunk := range strings.SplitSeq(css, "}") {
		selectors, body, ok := strings.Cut(chunk, "{")
		if !ok {
			continue
		}
		if !strings.Contains(selectors, selector) {
			continue
		}
		return body
	}

	t.Fatalf("no rule for %q in the stylesheet", selector)
	return ""
}

// cssProperty returns the value of a declaration inside a rule body.
func cssProperty(t *testing.T, body, property string) string {
	t.Helper()

	re := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(property) + `\s*:\s*([^;]+);`)
	match := re.FindStringSubmatch(body)
	require.NotNil(t, match, "the rule has no %s declaration", property)

	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(match[1]), "!important"))
}

// readCSS returns the contents of one of the app's stylesheets.
func readCSS(t *testing.T, name string) string {
	t.Helper()

	//nolint:gosec // The path is a test fixture under the package directory, not user input.
	css, err := os.ReadFile(filepath.Join("assets", "css", name))
	require.NoError(t, err)

	return string(css)
}

// parseColor turns a CSS color into its red, green and blue
// components. Hex and rgb() are the forms the app's stylesheets
// use; rgba() is composited over the background it sits on.
func parseColor(t *testing.T, value string, background [3]float64) [3]float64 {
	t.Helper()

	value = strings.TrimSpace(value)

	if strings.HasPrefix(value, "#") {
		hex := value[1:]
		if len(hex) == 3 {
			hex = string([]byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]})
		}
		require.Len(t, hex, 6, "only three- and six-digit hex colors are supported: %q", value)

		var out [3]float64
		for i := range out {
			n, err := strconv.ParseInt(hex[i*2:i*2+2], 16, 64)
			require.NoError(t, err)
			out[i] = float64(n)
		}
		return out
	}

	matches := regexp.MustCompile(`rgba?\(([^)]+)\)`).FindStringSubmatch(value)
	require.NotNil(t, matches, "cannot parse the color %q", value)

	parts := strings.Split(matches[1], ",")
	require.GreaterOrEqual(t, len(parts), 3, "cannot parse the color %q", value)

	var rgb [3]float64
	for i := range rgb {
		n, err := strconv.ParseFloat(strings.TrimSpace(parts[i]), 64)
		require.NoError(t, err, "cannot parse the color %q", value)
		rgb[i] = n
	}

	if len(parts) >= 4 {
		alpha, err := strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
		require.NoError(t, err, "cannot parse the color %q", value)
		for i := range rgb {
			rgb[i] = alpha*rgb[i] + (1-alpha)*background[i]
		}
	}

	return rgb
}

// relativeLuminance is the WCAG 2.x relative luminance.
func relativeLuminance(c [3]float64) float64 {
	channel := func(v float64) float64 {
		v /= 255
		if v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}

	return 0.2126*channel(c[0]) + 0.7152*channel(c[1]) + 0.0722*channel(c[2])
}

// contrastRatio is the WCAG 2.x contrast ratio between two colors.
func contrastRatio(a, b [3]float64) float64 {
	la, lb := relativeLuminance(a), relativeLuminance(b)
	hi, lo := math.Max(la, lb), math.Min(la, lb)

	return (hi + 0.05) / (lo + 0.05)
}

// TestPaletteMeetsWCAGAA pins the contrast of every color pair the
// app paints on top of another color. The threshold is 4.5:1 for
// normal text and 3:1 for large text (24px, or 18.66px bold).
func TestPaletteMeetsWCAGAA(t *testing.T) {
	base := readCSS(t, "base.css")
	dashboard := readCSS(t, "dashboard.css")

	white := [3]float64{255, 255, 255}

	tests := []struct {
		name      string
		css       string
		selector  string
		property  string
		against   [3]float64
		againstIn string
		threshold float64
	}{
		{
			name:      "the primary button's text on its fill",
			css:       base,
			selector:  ".button.is-primary",
			property:  "background-color",
			against:   white,
			threshold: 4.5,
		},
		{
			name:      "the primary button's text on its hover fill",
			css:       base,
			selector:  ".button.is-primary:hover",
			property:  "background-color",
			against:   white,
			threshold: 4.5,
		},
		{
			name:      "the page title on the page",
			css:       base,
			selector:  ".has-text-primary",
			property:  "color",
			against:   white,
			threshold: 4.5,
		},
		{
			name:      "the secondary text on the page",
			css:       base,
			selector:  ".has-text-grey",
			property:  "color",
			against:   white,
			threshold: 4.5,
		},
		{
			name:      "the secondary text on a grey panel",
			css:       base,
			selector:  ".has-text-grey",
			property:  "color",
			against:   [3]float64{245, 245, 245},
			threshold: 4.5,
		},
		{
			name:      "the static pill's text on its fill",
			css:       base,
			selector:  ".button.is-static",
			property:  "color",
			against:   [3]float64{245, 245, 245},
			threshold: 4.5,
		},
		{
			name:      "the success text on the page",
			css:       base,
			selector:  ".has-text-success",
			property:  "color",
			against:   white,
			threshold: 4.5,
		},
		{
			name:      "the card header's title on the gradient's light end",
			css:       base,
			selector:  ":root",
			property:  "--gradient-start",
			against:   white,
			threshold: 4.5,
		},
		{
			name:      "the card header's title on the gradient's dark end",
			css:       base,
			selector:  ":root",
			property:  "--gradient-end",
			against:   white,
			threshold: 4.5,
		},
		{
			name:      "the HAT banner's label on the card header",
			css:       dashboard,
			selector:  ".hat-banner-header-label",
			property:  "color",
			against:   [3]float64{72, 95, 199},
			threshold: 4.5,
		},
		{
			name:      "the HAT banner's name on the card header",
			css:       dashboard,
			selector:  ".hat-banner-header-name",
			property:  "color",
			against:   [3]float64{72, 95, 199},
			threshold: 4.5,
		},
		{
			name:      "the HAT banner's status on the card header",
			css:       dashboard,
			selector:  ".hat-banner-header-status",
			property:  "color",
			against:   [3]float64{72, 95, 199},
			threshold: 4.5,
		},
		{
			name:      "the HAT banner's label on its own light background",
			css:       dashboard,
			selector:  ".hat-banner-header-off .hat-banner-header-label",
			property:  "color",
			against:   [3]float64{237, 242, 247},
			threshold: 4.5,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := cssRule(t, tt.css, tt.selector)
			value := cssProperty(t, body, tt.property)

			foreground := parseColor(t, value, tt.against)
			ratio := contrastRatio(foreground, tt.against)

			assert.GreaterOrEqual(t, ratio, tt.threshold,
				"%s (%s) on %v is %.2f:1, under the %.1f:1 threshold",
				value, tt.property, tt.against, ratio, tt.threshold)
		})
	}
}

// TestVersionFooterMeetsWCAGAA pins the build-identity footer. It
// is white at 85% over the page gradient, so its contrast depends on
// the gradient's light end as well as on its own alpha.
func TestVersionFooterMeetsWCAGAA(t *testing.T) {
	base := readCSS(t, "base.css")

	gradientStart := parseColor(t,
		cssProperty(t, cssRule(t, base, ":root"), "--gradient-start"), [3]float64{255, 255, 255})

	footer := parseColor(t,
		cssProperty(t, cssRule(t, base, ".app-version-footer"), "color"), gradientStart)

	ratio := contrastRatio(footer, gradientStart)
	assert.GreaterOrEqual(t, ratio, 4.5,
		"the version footer is %.2f:1 on the page gradient, under 4.5:1", ratio)
}

// TestGlobalUserMenuMarkupBalances pins the user menu's markup.
//
// Two </div> tags used to sit at the end of the menu with no
// matching opening tags. The browser closed the page's container
// early to absorb them, which put every page's content outside the
// container: the menu card sat inset from the white panel's edge
// while the page title and the cards below it ran right up to it.
func TestGlobalUserMenuMarkupBalances(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("templates", "base.html"))
	require.NoError(t, err)

	const start = `{{define "global_user_menu"}}`
	from := bytes.Index(source, []byte(start))
	require.NotEqual(t, -1, from, "the base template must define the global user menu")

	rest := string(source[from+len(start):])
	if next := strings.Index(rest, "{{define"); next >= 0 {
		rest = rest[:next]
	}

	opened := strings.Count(rest, "<div")
	closed := strings.Count(rest, "</div>")

	assert.Equal(t, opened, closed,
		"the global user menu opens %d <div> tags and closes %d; the extra closers "+
			"make the browser close the page's container early", opened, closed)
}
