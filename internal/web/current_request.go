package web

import (
	"html/template"
	"strings"
)

// The values a page needs to know about the request it is being
// rendered for travel in the page's data map, not in a global.
//
// They used to live in a global pointer to the in-flight request,
// which any other request in flight at the same time overwrote. A
// form could then carry another request's CSRF token and be refused on
// submit, and the navigation could mark the wrong page as current
// (issue #117). The template layer fills the map with the values of
// the request being rendered (see pageTemplates.ExecuteTemplate), so
// two requests in flight can never read each other's values.

// currentPath returns the path of the request being rendered, or the
// empty string when the page does not know — a template rendered
// outside a request (a test, a background task).
func currentPath(data map[string]any) string {
	path, _ := data["CurrentPath"].(string)
	return path
}

// navCurrent returns the aria-current attribute for a navigation
// link when it points at the page being rendered, and the empty
// string otherwise.
//
// The navigation marks the link for the current page with
// aria-current="page", so a reader can see where they are. The
// attribute is the marker; the style for it lives with the menu.
func navCurrent(data map[string]any, path string) template.HTMLAttr {
	if !isCurrentPage(data, path) {
		return ""
	}
	return template.HTMLAttr(` aria-current="page"`)
}

// isCurrentPage reports whether a navigation link points at the page
// being rendered.
func isCurrentPage(data map[string]any, path string) bool {
	current := currentPath(data)
	if current == "" {
		return false
	}
	// A trailing slash is the same page.
	return strings.TrimSuffix(current, "/") == strings.TrimSuffix(path, "/")
}
