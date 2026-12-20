package web

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCSRFTokenTemplateFunc_RendersTheRequestToken pins the read
// path: a form template that uses {{ csrfToken $ }} carries the token
// of the request being rendered.
//
// The value travels in the page's data map, which the template layer
// fills from the request being rendered (see
// pageTemplates.ExecuteTemplate). It used to come from a global
// pointer to the in-flight request, which any other request in
// flight overwrote — so a form could carry another request's token
// and be refused on submit (issue #117).
func TestCSRFTokenTemplateFunc_RendersTheRequestToken(t *testing.T) {
	//nolint:gosec // G101 false positive: test fixture token, not a real credential.
	const expectedToken = "test-csrf-token-template-func-renders"

	tmpl, err := template.New("form").Funcs(template.FuncMap{
		"csrfToken": csrfToken,
	}).Parse(`<input type="hidden" name="csrf_token" value="{{ csrfToken $ }}">`)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	require.NoError(t, tmpl.ExecuteTemplate(rec, "form", map[string]any{
		"CSRFToken": expectedToken,
	}))

	body := rec.Body.String()
	assert.Contains(t, body, `name="csrf_token"`,
		"the template must render a csrf_token hidden input")
	assert.Contains(t, body, `value="`+expectedToken+`"`,
		"the value must be the token of the request being rendered, got %q", body)
}

// TestCSRFTokenTemplateFunc_EmptyWithoutAToken pins the safety
// net: when the page has no token, the helper returns an empty
// string. A form rendered with an empty csrf_token will not pass the
// POST-side CSRF check, which is the desired behavior — a form
// without a valid token must not be submittable.
func TestCSRFTokenTemplateFunc_EmptyWithoutAToken(t *testing.T) {
	tmpl, err := template.New("form").Funcs(template.FuncMap{
		"csrfToken": csrfToken,
	}).Parse(`<input type="hidden" name="csrf_token" value="{{ csrfToken $ }}">`)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	require.NoError(t, tmpl.ExecuteTemplate(rec, "form", map[string]any{}))

	body := rec.Body.String()
	assert.Contains(t, body, `value=""`,
		"without a token the value must be empty (the form will not pass CSRF on submit), got %q", body)
	assert.NotContains(t, body, "panic",
		"the template must not panic when the page has no token")
}

// TestPageTemplates_InjectTheRequestToken pins the integration
// point: the value a form carries is the CSRF cookie of the request
// being rendered, read from the request the middleware carries on
// the writer.
func TestPageTemplates_InjectTheRequestToken(t *testing.T) {
	const expectedToken = "test-page-templates-inject-the-token"

	handler, err := NewHandler(&database.DB{}, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/wfh", nil)
	//nolint:gosec // G124 false positive: test fixture cookie; Secure is not relevant.
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: expectedToken})
	rec := httptest.NewRecorder()
	rw := &requestWriter{ResponseWriter: rec, r: req}

	// The team page's "Add Team Member" form renders for an admin
	// whatever else the page has (or has not) got.
	data := map[string]any{"IsAdmin": true, "Template": "team"}
	require.NoError(t, handler.tmpl.ExecuteTemplate(rw, "team.html", data))

	assert.Equal(t, expectedToken, data["CSRFToken"],
		"the template layer must put the request's cookie value in the page's data map")
	assert.Contains(t, rec.Body.String(), `value="`+expectedToken+`"`,
		"the form must carry the cookie value of the request being rendered")
}

// TestAllFormTemplatesHaveCSRFToken is a meta-test that
// walks every form template in the embed and asserts each
// one contains a {{ csrfToken }} reference. This is the
// migration pin: any form template that doesn't add the
// CSRF field will be flagged by this test, and the test
// list itself is the checklist of which templates still
// need migration. As templates are migrated and the test
// passes, the form surface is complete.
func TestAllFormTemplatesHaveCSRFToken(t *testing.T) {
	// The template list is small enough to enumerate by hand
	// here. Each entry is a template file with a <form
	// method="POST"> that needs the csrf_token field.
	required := []string{
		"base.html",
		"team.html",
		"calendar.html",
		"database_restore.html",
		"wfh_purge.html",
		"swaps.html",
		"wfh_swap_inbox.html",
		"wfh_request.html",
		"leave_management.html",
		"dashboard.html",
		"wfh_manage.html",
		"wfh_swap.html",
		"wfh_list.html",
		"calendar_subscriptions.html",
		"leave_report.html",
		"schedule_generate.html",
		"leave_report_sick.html",
		"wfh_mark.html",
	}
	for _, name := range required {
		t.Run(name, func(t *testing.T) {
			body, err := templateFS.ReadFile("templates/" + name)
			require.NoError(t, err, "template %s not found", name)
			assert.Contains(t, string(body), "csrf_token",
				"template %s must include the csrf_token field — without it, a POST through the form will be rejected by the CSRF middleware",
				name)
		})
	}
}
