package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGlobalUserMenu_MarksTheCurrentPage checks that the menu marks
// the link for the page being rendered, so a reader can see where
// they are. The mark is aria-current="page" — the attribute, not a
// class, so it survives a restyle.
func TestGlobalUserMenu_MarksTheCurrentPage(t *testing.T) {
	handler, err := NewHandler(&database.DB{}, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	// The page's data map carries the path being rendered: the
	// template layer reads it from the request the middleware carries
	// on the writer, and a template rendered outside a request has
	// no path at all.
	render := func(path string, isAdmin bool) string {
		data := map[string]any{
			"User":        map[string]any{"Email": "alice@example.com", "Name": "Alice"},
			"IsAdmin":     isAdmin,
			"Template":    "dashboard",
			"CurrentPath": path,
		}
		w := httptest.NewRecorder()
		require.NoError(t, handler.tmpl.ExecuteTemplate(w, "global_user_menu", data))
		return w.Body.String()
	}

	body := render("/leave/requests", true)
	assert.Contains(t, body, `href="/leave/requests" class="app-nav-item" aria-current="page"`,
		"the link for the page being rendered must be marked")
	assert.NotContains(t, body, `href="/team" class="app-nav-item" aria-current="page"`,
		"only the current page may be marked")
	assert.Equal(t, 1, strings.Count(body, `aria-current="page"`),
		"exactly one link may carry the mark")

	// The admin section is its own group, so the two lists no longer
	// share one.
	assert.Contains(t, body, `id="appNavAdmin"`,
		"an admin must see the admin section")

	// A member gets no admin section at all.
	member := render("/leave/requests", false)
	assert.NotContains(t, member, `id="appNavAdmin"`,
		"a member must not see the admin section")
	assert.NotContains(t, member, `href="/team"`,
		"a member must not see the admin entries")
}

// TestGlobalUserMenu_MarksNothingWithoutARequest checks that a
// template rendered outside a request marks nothing: there is no
// page to be on.
func TestGlobalUserMenu_MarksNothingWithoutARequest(t *testing.T) {
	handler, err := NewHandler(&database.DB{}, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	data := map[string]any{
		"User":     map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":  true,
		"Template": "dashboard",
	}
	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "global_user_menu", data))

	assert.NotContains(t, w.Body.String(), `aria-current="page"`,
		"without a request there is no current page to mark")
}
