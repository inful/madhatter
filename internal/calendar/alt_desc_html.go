package calendar

import (
	"html"
	"html/template"
	"strings"

	ics "github.com/arran4/golang-ical"
)

const htmlContentType = "text/html"

func setAltDescHTML(event *ics.VEvent, htmlBody string) {
	if event == nil {
		return
	}
	if strings.TrimSpace(htmlBody) == "" {
		return
	}

	// Keep this as a single logical line; the ics serializer will fold as needed.
	value := "<html><body>" + htmlBody + "</body></html>"
	event.AddProperty("X-ALT-DESC", value, ics.WithFmtType(htmlContentType))
}

// htmlHeading returns a heading with the text escaped once.
//
// The value is template.HTML, not a plain string: the helpers build
// the markup themselves, and html/template escapes a plain string
// again — so the body carried "&lt;h3&gt;HAT day (Bob)&lt;/h3&gt;"
// and Outlook showed the literal text "<h3>HAT day (Bob)</h3>"
// instead of a heading.
func htmlHeading(text string) template.HTML {
	//nolint:gosec // G203: the text is escaped right here; the value is markup the helper built itself.
	return template.HTML("<h3>" + html.EscapeString(text) + "</h3>")
}

// htmlParagraph returns a paragraph with the text escaped once. See
// htmlHeading for why the value is template.HTML.
func htmlParagraph(text string) template.HTML {
	//nolint:gosec // G203: the text is escaped right here; the value is markup the helper built itself.
	return template.HTML("<p>" + html.EscapeString(text) + "</p>")
}
