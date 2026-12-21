package web

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"time"

	"github.com/inful/madhatter/internal/envutil"
	"github.com/inful/madhatter/internal/version"
)

//go:embed templates/*.html
var templateFS embed.FS

// pageTemplates wraps the parsed templates so that a render can fill
// the page's data map with the values that belong to the request the
// page is being rendered for: the CSRF token, the current path and
// the pending leave count.
//
// The values are read from the request the middleware carries on the
// response writer (see requestWriter). They used to be read from a
// global pointer to the in-flight request, which any other request in
// flight at the same time overwrote — so a form could carry another
// request's CSRF token and be refused on submit (issue #117).
type pageTemplates struct {
	*template.Template
}

// ExecuteTemplate renders a page template with the per-request values
// in the data map. A render outside a request (a test, a background
// task) leaves the map alone: the helpers then see no values, which
// is the safe default.
func (t *pageTemplates) ExecuteTemplate(w http.ResponseWriter, name string, data any) error {
	if m, ok := data.(map[string]any); ok {
		if rw, ok := w.(*requestWriter); ok {
			m["CSRFToken"] = csrfTokenFor(rw.r)
			m["CurrentPath"] = rw.r.URL.Path
			m["PendingLeaveCount"] = rw.pendingLeaveCount
		}
	}
	return t.Template.ExecuteTemplate(w, name, data)
}

func parseTemplates() (*pageTemplates, error) {
	var tmpl *template.Template

	// The festive-theme gate is resolved here, once, because
	// parseTemplates runs at Handler construction — the same point
	// the other operator toggles (CONFETTI_ENABLED, SNOW_ENABLED,
	// …) are resolved. The theme is on by default; operators turn
	// it off with CHRISTMAS_THEME_ENABLED=false.
	christmasEnabled := envutil.Bool("CHRISTMAS_THEME_ENABLED", true)

	funcMap := template.FuncMap{
		// version returns the build identity of the running
		// binary as set via ldflags at link time. Falls back
		// to "dev" when unset so test fixtures and dev builds
		// render without crashing. Surfaced in the footer of
		// every page so users can see exactly which build they
		// are looking at when filing a bug.
		"version": version.Current,
		// ganttStyle places a bar on its lane. The two numbers are
		// computed floats, so they need no escaping — but html/template
		// rejects a style attribute holding more than one declaration,
		// so the value goes in as trusted CSS.
		"ganttStyle": func(left, width float64) template.CSS {
			//nolint:gosec // The numbers are computed floats, not input.
			return template.CSS(fmt.Sprintf("left: %.4f%%; width: %.4f%%;", left, width))
		},
		// ganttAxisStyle sets the chart's size and its column template
		// on the chart element. Both values are computed, not input, so
		// they need no escaping — but html/template rejects a style
		// attribute holding more than one declaration, so the value
		// goes in as trusted CSS.
		"ganttAxisStyle": func(trackWidth, columnTemplate string) template.CSS {
			//nolint:gosec // The values are computed, not input.
			return template.CSS(fmt.Sprintf("--gantt-track-width: %srem; --gantt-columns: %s;", trackWidth, columnTemplate))
		},
		// currentDay returns today's date as a YYYY-MM-DD string.
		// Used by the base template's
		// `<meta name="current-day" content="...">` tag, which the
		// day-rollover.js wrapper reads on the client to detect
		// "stale tab open past midnight". Pages that populate
		// data["Today"] with a server-side date use that value
		// directly (so the meta tag is consistent with the rest
		// of the dashboard's date arithmetic); pages that don't
		// fall back to the client's clock via this helper so the
		// meta tag is never empty.
		"currentDay": currentDayForTemplate,
		// currentDayFromData returns data["Today"] if present,
		// else currentDayForTemplate(). Templates call this so
		// the dashboard's `<meta name="current-day" content="...">`
		// matches the server-rendered schedule date when
		// available, falling back to the client clock otherwise.
		"currentDayFromData": currentDayFromDataForTemplate,
		// xmasTheme reports whether the festive theme applies to
		// the page being rendered: the operator gate
		// (CHRISTMAS_THEME_ENABLED, resolved once at construction
		// above, default on) AND the calendar window (18-24
		// December inclusive). The argument is the page's
		// YYYY-MM-DD "today" — the same value the current-day
		// meta tag carries. An unparseable value falls back to
		// the server clock so a page that renders no usable date
		// still gets the right season instead of an error.
		"xmasTheme": xmasThemeForTemplate(christmasEnabled),
		// csrfToken is the template helper that injects the
		// CSRF cookie value of the request the page is being
		// rendered for as a hidden form field. Form templates
		// use it as
		// `<input type="hidden" name="csrf_token" value="{{ csrfToken $ }}">`
		// to participate in the double-submit CSRF pattern
		// enforced by csrfMiddleware. The value is read from
		// the page's data map, which the template layer fills
		// with the values of the request being rendered. It
		// returns the empty string outside a request scope
		// (tests, background tasks) so a form rendered
		// without a valid cookie fails the CSRF POST check
		// rather than passing it with a default value.
		"csrfToken": csrfToken,
		// navCurrent returns the aria-current attribute for a
		// navigation link when it points at the page being rendered,
		// and the empty string otherwise. The menu uses it to mark
		// where the reader is.
		"navCurrent": navCurrent,
		// pendingLeaveCount returns the number of leave requests
		// waiting for a decision, so the menu can show the
		// count next to the "Approve Leave" entry. Zero when the
		// count is not known.
		"pendingLeaveCount": pendingLeaveCount,
		"dict": func(values ...any) map[string]any {
			if len(values)%dictKeyValuePairs != 0 {
				panic("dict requires an even number of arguments")
			}

			dict := make(map[string]any, len(values)/dictKeyValuePairs)
			for i := 0; i < len(values); i += dictKeyValuePairs {
				key, ok := values[i].(string)
				if !ok {
					panic("dict keys must be strings")
				}
				dict[key] = values[i+1]
			}

			return dict
		},
		"render": func(name string, data any) (template.HTML, error) {
			if tmpl == nil {
				return "", errors.New("templates not initialized")
			}

			var buf bytes.Buffer
			if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
				return "", err
			}
			//nolint:gosec // This HTML is generated by html/template and is already context-escaped.
			return template.HTML(buf.String()), nil
		},
		"renderAttrOptional": func(name string, data any) (template.HTMLAttr, error) {
			if tmpl == nil {
				return "", errors.New("templates not initialized")
			}

			if tmpl.Lookup(name) == nil {
				return "", nil
			}

			var buf bytes.Buffer
			if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
				return "", err
			}
			//nolint:gosec // This HTML attribute is generated by html/template and is already context-escaped.
			return template.HTMLAttr(buf.String()), nil
		},
	}

	tmpl, err := template.New("base").Funcs(funcMap).ParseFS(templateFS, "templates/*.html")
	if err != nil {
		return nil, err
	}

	return &pageTemplates{Template: tmpl}, nil
}

// currentDayForTemplate returns today's date as a YYYY-MM-DD
// string in the server's local time zone. Used by the
// current-day meta tag on pages that don't have a server-
// computed "today" (e.g. login screen, calendar subscriptions).
// Pages that do have a server-computed today (the dashboard)
// use currentDayFromDataForTemplate so the meta tag matches
// the rest of the page's date arithmetic.
func currentDayForTemplate() string {
	// UTC: the app's day is the UTC day (see the dashboard's "today").
	return time.Now().UTC().Format("2006-01-02")
}

// xmasThemeForTemplate returns the template helper that reports
// whether the festive theme applies to the page being rendered.
// The operator gate is captured once, at Handler construction;
// the calendar window is evaluated per render against the page's
// "today" so a long-lived server picks the season up without a
// restart.
//
// The day argument is the page's YYYY-MM-DD date — the same value
// the current-day meta tag carries. An unparseable value falls
// back to the server clock: a page that renders no usable date
// still gets the right season rather than an error.
func xmasThemeForTemplate(enabled bool) func(day string) bool {
	return func(day string) bool {
		if !enabled {
			return false
		}
		t, err := time.Parse(time.DateOnly, day)
		if err != nil {
			// UTC: the app's day is the UTC day.
			t = time.Now().UTC()
		}
		return isChristmasSeason(t)
	}
}

// currentDayFromDataForTemplate returns data["Today"] when
// present (dashboard path), else falls back to the server's
// current date (other paths). Templates use this so the
// meta tag matches whichever "today" the rest of the page
// was rendered against.
func currentDayFromDataForTemplate(data map[string]any) string {
	if v, ok := data["Today"].(string); ok && v != "" {
		return v
	}
	return currentDayForTemplate()
}
