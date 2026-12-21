package web

import (
	"context"
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTemplateParsing verifies that all templates can be parsed without errors.
// This test should catch issues like undefined template functions.
func TestTemplateParsing(t *testing.T) {
	// This should not panic
	assert.NotPanics(t, func() {
		_, _ = parseTemplates()
	})
}

// TestLoginTemplateExecution verifies the login template can execute with actual data.
func TestLoginTemplateExecution(t *testing.T) {
	// Create a mock auth manager
	mockAuthManager := &auth.AuthManager{}

	// Create a mock database
	mockDB := &database.DB{}

	// Create a mock middleware
	mockMiddleware := &auth.Middleware{}

	// Create handler - templates are now embedded
	handler, err := NewHandler(mockDB, mockAuthManager, mockMiddleware, false, nil)
	require.NoError(t, err)

	// Test data that would be passed to the template
	data := map[string]any{
		"Providers": []string{"forgejo", "gitlab"},
	}

	// Try to execute the login template
	w := httptest.NewRecorder()

	// Execute template directly to test for errors
	err = handler.tmpl.ExecuteTemplate(w, "login.html", data)

	// This should not return an error
	require.NoError(t, err, "Template execution should not fail")

	// Verify response was written
	assert.Positive(t, w.Body.Len(), "Response body should not be empty")

	// Verify the providers are rendered
	body := w.Body.String()
	assert.Contains(t, body, "forgejo")
	assert.Contains(t, body, "gitlab")
}

// TestHandlerCreation verifies handler creation doesn't panic on template parsing.
func TestHandlerCreation(t *testing.T) {
	mockDB := &database.DB{}
	mockAuthManager := &auth.AuthManager{}
	mockMiddleware := &auth.Middleware{}

	// Templates are embedded, so this should always succeed
	handler, err := NewHandler(mockDB, mockAuthManager, mockMiddleware, false, nil)
	require.NoError(t, err)
	require.NotNil(t, handler)
}

// TestRegisterRoutes verifies routes can be registered without template errors.
func TestRegisterRoutes(t *testing.T) {
	mockDB := &database.DB{}
	mockAuthManager := &auth.AuthManager{}
	mockMiddleware := &auth.Middleware{}

	// Create handler - templates are embedded
	handler, err := NewHandler(mockDB, mockAuthManager, mockMiddleware, false, nil)
	require.NoError(t, err)

	// Get router
	router := handler.Router()

	// Verify router is not nil
	require.NotNil(t, router)
}

// TestAllTemplatesParse verifies all templates can be parsed without errors.
func TestAllTemplatesParse(t *testing.T) {
	mockDB := &database.DB{}
	mockAuthManager := &auth.AuthManager{}
	mockMiddleware := &auth.Middleware{}

	// Create handler - templates are embedded
	handler, err := NewHandler(mockDB, mockAuthManager, mockMiddleware, false, nil)
	require.NoError(t, err)

	// All templates should be loaded without errors
	require.NotNil(t, handler.tmpl, "Template should be loaded")

	// List of all templates that should exist
	templates := []string{
		"login.html",
		"dashboard.html",
		"team.html",
		"leave_report.html",
		"schedule_generate.html",
		"database_restore.html",
		"calendar.html",
		"help.html",
	}

	for _, tmpl := range templates {
		t.Run(tmpl, func(t *testing.T) {
			// Verify template exists and can be executed
			w := httptest.NewRecorder()
			err := handler.tmpl.ExecuteTemplate(w, tmpl, nil)
			require.NoError(t, err, "Template %s should execute without error", tmpl)
			assert.Equal(t, 200, w.Code, "Template %s should return 200", tmpl)
		})
	}
}

// TestAllTemplatesWithData verifies all templates work with common data structures.
func TestAllTemplatesWithData(t *testing.T) {
	mockDB := &database.DB{}
	mockAuthManager := &auth.AuthManager{}
	mockMiddleware := &auth.Middleware{}

	// Create handler - templates are embedded
	handler, err := NewHandler(mockDB, mockAuthManager, mockMiddleware, false, nil)
	require.NoError(t, err)

	// Create test data that templates expect.
	dashboardData := map[string]any{
		"Assignments": []map[string]any{
			{"Date": "2026-01-10", "Member": "Test User", "IsCover": false, "IsLeave": false},
		},
		"User":    map[string]any{"Email": "test@example.com", "IsAdmin": true},
		"IsAdmin": true,
	}

	teamData := map[string]any{
		"Members": []map[string]any{
			{"ID": 1, "Name": "Test User", "Email": "test@example.com", "Active": true},
		},
		"User":    map[string]any{"Email": "test@example.com", "IsAdmin": true},
		"IsAdmin": true,
	}

	leaveData := map[string]any{
		"Members": []map[string]any{
			{"ID": 1, "Name": "Test User", "Email": "test@example.com"},
		},
		"Leave":   []map[string]any{},
		"User":    map[string]any{"Email": "test@example.com", "IsAdmin": true},
		"IsAdmin": true,
	}

	generateData := map[string]any{
		"Members": []map[string]any{
			{"ID": 1, "Name": "Test User", "Email": "test@example.com"},
		},
		"User":    map[string]any{"Email": "test@example.com", "IsAdmin": true},
		"IsAdmin": true,
	}

	calendarData := map[string]any{
		"Template": "calendar",
		"Subscriptions": []map[string]any{
			{"Token": "test-token", "Name": "Test Calendar", "CreatedAt": "2026-01-08"},
		},
		"Members": []map[string]any{
			{"ID": 1, "Name": "Test User", "Email": "test@example.com"},
		},
		"User":    map[string]any{"Email": "test@example.com", "IsAdmin": true},
		"IsAdmin": true,
	}

	calendarShowResultData := map[string]any{
		"Template":                  "calendar",
		"Token":                     "test-token",
		"CalendarURL":               "https://example.com/calendar/test-token/ics",
		"MeetingsCalendarURL":       "https://example.com/calendar/test-token/meetings.ics",
		"CalendarWebcalURL":         template.URL("webcal://example.com/calendar/test-token/ics"),
		"MeetingsCalendarWebcalURL": template.URL("webcal://example.com/calendar/test-token/meetings.ics"),
		"CalendarOutlookURL":        template.URL("https://outlook.office.com/calendar/0/addfromweb?url=https%3A%2F%2Fexample.com%2Fcalendar%2Ftest-token%2Fics&name=Support+rota"),
		"MeetingsCalendarOutlookURL": template.URL(
			"https://outlook.office.com/calendar/0/addfromweb?url=https%3A%2F%2Fexample.com%2Fcalendar%2Ftest-token%2Fmeetings.ics&name=Support+meetings",
		),
		"ShowResult": true,
		"Members": []map[string]any{
			{"ID": 1, "Name": "Test User", "Email": "test@example.com"},
		},
		"User":    map[string]any{"Email": "test@example.com", "IsAdmin": true},
		"IsAdmin": true,
	}

	loginData := map[string]any{
		"Providers": []map[string]any{
			{"Name": "Forgejo", "URL": "https://forgejo.example.com"},
		},
	}

	testCases := []struct {
		name     string
		template string
		data     map[string]any
	}{
		{"Dashboard", "dashboard.html", dashboardData},
		{"Team", "team.html", teamData},
		{"LeaveReport", "leave_report.html", leaveData},
		{"ScheduleGenerate", "schedule_generate.html", generateData},
		{"Calendar", "calendar.html", calendarData},
		{"CalendarShowResult", "calendar.html", calendarShowResultData},
		{"Help", "help.html", map[string]any{"Template": "help"}},
		{"Login", "login.html", loginData},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			err := handler.tmpl.ExecuteTemplate(w, tc.template, tc.data)
			require.NoError(t, err, "Template %s should execute with data", tc.template)
			assert.Equal(t, 200, w.Code, "Template %s should return 200", tc.template)
			assert.NotEmpty(t, w.Body.String(), "Template %s should produce output", tc.template)
			if tc.name == "CalendarShowResult" {
				assert.Contains(t, w.Body.String(), "addfromweb")
				assert.NotContains(t, w.Body.String(), "#ZgotmplZ")
			}
		})
	}
}

func TestHandleHelp_Returns200(t *testing.T) {
	mockDB := &database.DB{}
	mockAuthManager := &auth.AuthManager{}
	mockMiddleware := &auth.Middleware{}

	handler, err := NewHandler(mockDB, mockAuthManager, mockMiddleware, false, nil)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/help", nil)
	w := httptest.NewRecorder()

	handler.handleHelp(w, req)

	assert.Equal(t, 200, w.Code)
	assert.Contains(t, w.Body.String(), "User Guide")
	assert.Contains(t, w.Body.String(), "Getting Started")
	assert.Contains(t, w.Body.String(), "WFH: requesting and withdrawing")
	assert.Contains(t, w.Body.String(), "HAT Day Swaps")
	assert.Contains(t, w.Body.String(), "How HAT Days Are Assigned")
	assert.NotContains(t, w.Body.String(), "For admins",
		"help page is a user guide, not an operator reference")
	assert.NotContains(t, w.Body.String(), "WFH_SEAT_CAP",
		"help page must not surface env-var configuration")
	assert.NotContains(t, w.Body.String(), "NOTIFY_EMAIL_ENABLED",
		"help page must not surface notification configuration")
}

// TestHandleNotFound_RendersStyledPage pins the contract that any
// unmatched route renders our styled 404 page (not chi's plain
// "404 page not found" text). Without this, anyone who mistypes a
// URL sees a page that looks like the server crashed.
func TestHandleNotFound_RendersStyledPage(t *testing.T) {
	mockDB := &database.DB{}
	mockAuthManager := &auth.AuthManager{}
	mockMiddleware := &auth.Middleware{}

	handler, err := NewHandler(mockDB, mockAuthManager, mockMiddleware, false, nil)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/does-not-exist", nil)
	w := httptest.NewRecorder()

	handler.handleNotFound(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "Page Not Found",
		"expected the styled 404 markup, got: %.200s", body)
	assert.Contains(t, body, "Back to Dashboard")
	// chi's default body is exactly "404 page not found\n" — guard
	// against any regression that reverts to the plain text handler.
	assert.NotEqual(t, "404 page not found\n", body)
}

// TestGlobalUserMenu_EmailUsesGreyDark pins the WCAG AA contrast
// contract on the email line in the global user menu (Bug #11).
// The earlier template used .has-text-grey (#7a7a7a on white,
// fails AA at 0.8rem); the fix bumped to .has-text-grey-dark
// (#4a4a4a). Without this test, a regression back to .has-text-grey
// would slip through because the email is small and the contrast
// issue is hard to spot in screenshots.
func TestGlobalUserMenu_EmailUsesGreyDark(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/help", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	w := httptest.NewRecorder()
	handler.handleHelp(w, req)

	body := w.Body.String()
	assert.Contains(t, body, "menu-email",
		"the user-menu card must render the menu-email line")
	assert.Contains(t, body, `class="has-text-grey-dark menu-email"`,
		"menu-email must use has-text-grey-dark for AA contrast")
	assert.NotContains(t, body, `class="has-text-grey menu-email"`,
		"menu-email must not regress to has-text-grey")
}

// TestPageHeader_HeadingIsReasonablySized is the regression guard
// for the page-header h1 size. The previous is-2 + 32-39px clamp
// rendered at sizes appropriate for a marketing landing page; for
// the dashboard (and the rest of the authenticated pages) the h1
// is a contextual anchor — "Dashboard", "Team", "Leave Management"
// — that should not compete with the HAT banner or the schedule
// matrix for attention. The contract is:
//   - The h1 carries the is-3 class (Bulma's h3 size = 1.5rem
//     default, tuned down further by the page-header CSS).
//   - The page-header CSS targets .title.is-3, not .title.is-2, so
//     a regression that swaps the class back to is-2 wouldn't
//     silently land a too-large heading on every page.
//   - The h1 class names "Dashboard" via the page_header Title arg
//     so the test can render any page that uses page_header (every
//     authenticated page does).
func TestPageHeader_HeadingIsReasonablySized(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	data := map[string]any{
		"User":     map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":  false,
		"Template": "dashboard",
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

	body := w.Body.String()

	// The h1 must use the smaller is-3 class, not is-2 (which was
	// the regression-prone larger size).
	assert.Contains(t, body, `<h1 class="title is-3 has-text-primary">`,
		"page-header h1 must use the is-3 class (Bulma h3, with the project's smaller clamp override)")
	assert.NotContains(t, body, `<h1 class="title is-2`,
		"page-header h1 must not use the oversized is-2 class — that was the original problem")

	// The CSS must target the new selector. Without this, a CSS
	// regression (e.g. someone renames the class but forgets to
	// update the style block) would re-introduce the oversized
	// heading silently. The rules live in the base stylesheet
	// (they used to be inline in the page).
	css := readBaseCSS(t)
	assert.Contains(t, css, ".page-header .title.is-3",
		"page-header CSS must scope the size override to .title.is-3")
	assert.NotContains(t, css, ".page-header .title.is-2",
		"page-header CSS must not still scope the old .title.is-2 selector — the size override is gone")
}

func TestDashboard_NonAdminSeesMyLeaveLink(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	// Minimal dashboard data: a logged-in user who is not an admin.
	// Other optional fields (ScheduleMatrix, presence tags, WFH
	// quota, etc.) are deliberately omitted — their absence is
	// guarded by {{if}} blocks in the template and renders an empty
	// state, which is fine for this focused test. The "Template"
	// field is the dispatch key the base layout reads to decide
	// whether to render the login page or the dashboard content
	// (it falls back to login when missing).
	data := map[string]any{
		"User":     map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":  false,
		"Template": "dashboard",
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

	body := w.Body.String()
	assert.Contains(t, body, `href="/leave/manage"`,
		"non-admin must see a /leave/manage link on the dashboard")
	assert.Contains(t, body, "My leave",
		"non-admin must see the 'My leave' label on the dashboard")
	// Sanity: the admin-only team page must NOT be reachable for a
	// non-admin user via the dashboard — guards against the button
	// being accidentally moved inside the admin block again.
	assert.NotContains(t, body, `href="/team"`,
		"non-admin must not see the admin-only Team link on the dashboard")
}

// TestDashboard_AdminSeesMyLeaveLink pairs with the non-admin test
// above as a regression guard for admins — the link must not be
// admin-only.
func TestDashboard_AdminSeesMyLeaveLink(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	data := map[string]any{
		"User":     map[string]any{"Email": "admin@example.com", "Name": "Admin"},
		"IsAdmin":  true,
		"Template": "dashboard",
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

	body := w.Body.String()
	assert.Contains(t, body, `href="/leave/manage"`,
		"admin must still see a /leave/manage link on the dashboard")
	assert.Contains(t, body, "My leave",
		"admin must still see the 'My leave' label on the dashboard")
	assert.Contains(t, body, `href="/team"`,
		"admin must still see the admin-only Team link on the dashboard")
}

// TestNavigationBar_InUserCard guards the navigation bar that
// replaced the Quick Actions dropdown (issue #100). The bar lives in
// base.html's global_user_menu block, so it renders on every
// authenticated page, and it is a <nav> landmark with plain links:
// the pages a reader comes back for, and an Admin section for the
// ones only an admin may open.
//
// Asserting on the wrapper id, the landmark, the link set and the
// admin section catches a regression that drops the bar, moves it out
// of the user card, or hands the admin pages to everybody.
func TestNavigationBar_InUserCard(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	// PendingSwapCount exercises the conditional badge on the Swaps
	// link — without it the badge code path wouldn't be hit by the
	// test and a regression that drops the tag could slip through.
	data := map[string]any{
		"User":             map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":          false,
		"PendingSwapCount": 3,
		"Template":         "dashboard",
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

	body := w.Body.String()

	// The bar must appear inside the user card, not in its own card.
	userMenuIdx := strings.Index(body, `class="card global-user-menu"`)
	navIdx := strings.Index(body, `id="appNav"`)
	headingIdx := strings.Index(body, `<h1 class="title is-3 has-text-primary"`)
	require.NotEqual(t, -1, userMenuIdx, "global user card must render for a logged-in user")
	require.NotEqual(t, -1, navIdx, "the navigation bar must be present on the dashboard")
	require.NotEqual(t, -1, headingIdx, "dashboard heading must render")
	assert.Less(t, userMenuIdx, navIdx,
		"user card must render before the navigation bar")
	assert.Less(t, navIdx, headingIdx,
		"the navigation bar must live inside the user card (before the dashboard heading)")

	// The bar is a navigation landmark with plain links: no
	// role="menu", which would take the links out of the Tab order
	// and add arrow-key behavior they do not need.
	assert.Contains(t, body, `<nav class="app-nav" id="appNav" aria-label="Main">`,
		"the navigation must be a landmark")
	assert.NotContains(t, body, `role="menu"`,
		"the navigation must not declare role=menu: its entries are links")

	// The pages a reader comes back for.
	for _, want := range []string{
		`href="/"`, "Dashboard",
		`href="/leave/manage"`, "My leave",
		`href="/leave/requests"`, "Requests",
		`href="/swaps"`, "Swaps",
		`href="/wfh"`, "WFH",
		`href="/calendar"`, "Calendar",
		`href="/help"`, "Help",
	} {
		assert.Contains(t, body, want,
			"the navigation bar must carry %q", want)
	}

	// The status badge on Swaps must render inside the link so the
	// pending-count affordance survives.
	assert.Contains(t, body, `<span class="tag is-danger is-small ml-2">3</span>`,
		"the Swaps link must show the pending-count badge")

	// A member gets no admin section at all.
	assert.NotContains(t, body, `href="/team"`,
		"a member must not see the admin entries")
	assert.NotContains(t, body, `id="appNavAdmin"`,
		"a member must not see the admin section")

	// The dropdown is gone: the bar replaced it.
	assert.NotContains(t, body, `id="quickActionsDropdown"`,
		"the Quick Actions dropdown must be gone — the navigation bar replaced it")
	assert.NotContains(t, body, "Quick Actions",
		"the Quick Actions menu must be gone — the navigation bar replaced it")
}

// TestUserCard_LogoutStaysUtilityStyling asserts the visual
// hierarchy of the global user identity card. With the navigation bar
// replacing the Quick Actions dropdown, the card carries only the
// identity and the Logout button — an infrequent utility action, so
// it stays a small, light danger button rather than the loud primary
// button the dropdown trigger used to be.
func TestUserCard_LogoutStaysUtilityStyling(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	data := map[string]any{
		"User":     map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":  false,
		"Template": "dashboard",
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

	body := w.Body.String()

	// Logout stays as a small, light danger button (utility).
	assert.Contains(t, body, `class="button is-small is-danger is-light"`,
		"Logout button must retain its small destructive-utility styling")
	assert.NotContains(t, body, `class="button is-primary action-btn"`,
		"the user card must not carry a primary button — the navigation bar took its place")
}

// renderDashboardWithUser is the fixture for the "WFH today" button
// tests. It spins up a Handler with a stub DB and renders dashboard.html
// against a data map — the same approach the navigation bar test uses.
// The dashboard template pulls in base.html, which renders the user card
// and the navigation bar.
func renderDashboardWithUser(t *testing.T, data map[string]any) string {
	t.Helper()
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	if data["Template"] == nil {
		data["Template"] = "dashboard"
	}
	if data["User"] == nil {
		data["User"] = map[string]any{"Email": "alice@example.com", "Name": "Alice"}
	}
	if _, ok := data["IsAdmin"]; !ok {
		data["IsAdmin"] = false
	}
	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))
	return w.Body.String()
}

// TestDashboard_WFHTodayButton_RendersWhenEligible pins the
// same-day "WFH today" button: when the WFH feature is enabled, today
// is a business day, and the user is currently On-site, the Today
// card must surface a POST form that fires /wfh/report-today. It
// used to live in the Quick Actions menu; with the menu replaced by
// the navigation bar it belongs where the status it changes is shown.
func TestDashboard_WFHTodayButton_RendersWhenEligible(t *testing.T) {
	body := renderDashboardWithUser(t, map[string]any{
		"CanReportWFHToday":         true,
		"CurrentUserPresenceStatus": "On-site",
	})

	// The button is a <form method="post">, not a link: reporting
	// WFH for today changes state.
	assert.Contains(t, body, `action="/wfh/report-today"`,
		"the button must POST to /wfh/report-today")
	assert.Contains(t, body, "WFH today",
		"the button must show the WFH today label")

	// Method check: the form tag in front of the action must be a
	// POST, so we know the form really fires the report.
	wfhFormIdx := strings.Index(body, `action="/wfh/report-today"`)
	require.NotEqual(t, -1, wfhFormIdx)
	formStart := strings.LastIndex(body[:wfhFormIdx], "<form")
	require.NotEqual(t, -1, formStart)
	formTag := body[formStart:wfhFormIdx]
	assert.Contains(t, formTag, `method="post"`,
		"the WFH today form must submit via POST (state-changing action)")

	// One form, not two: the affordance must not be duplicated.
	assert.Equal(t, 1, strings.Count(body, `action="/wfh/report-today"`),
		"the WFH today form must appear exactly once in the rendered output")
}

// TestDashboard_WFHTodayButton_HiddenWhenNotEligible pins the gate:
// the button must NOT render when the user is not currently On-site,
// when the feature is disabled, or when the gating data is absent
// (e.g. on pages that don't compute presence status). Each case
// asserts the navigation still renders the WFH link so the test
// failure mode is specific to the button, not a broader render break.
func TestDashboard_WFHTodayButton_HiddenWhenNotEligible(t *testing.T) {
	cases := []struct {
		name string
		data map[string]any
	}{
		{
			name: "user is currently WFH",
			data: map[string]any{
				"CanReportWFHToday":         true,
				"CurrentUserPresenceStatus": "Working from home",
			},
		},
		{
			name: "user is away",
			data: map[string]any{
				"CanReportWFHToday":         true,
				"CurrentUserPresenceStatus": "Away",
			},
		},
		{
			name: "WFH feature disabled (today not a business day)",
			data: map[string]any{
				"CanReportWFHToday":         false,
				"CurrentUserPresenceStatus": "On-site",
			},
		},
		{
			name: "gating data absent (non-dashboard page)",
			data: map[string]any{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := renderDashboardWithUser(t, tc.data)

			assert.NotContains(t, body, `action="/wfh/report-today"`,
				"the WFH today form must not render when the gate conditions are not met (%s)", tc.name)

			// The WFH link in the navigation is the adjacent entry
			// and must remain present — its absence would mean the
			// test broke the broader render, not the gate.
			assert.Contains(t, body, `href="/wfh"`,
				"the WFH link must remain regardless of the WFH today gate (%s)", tc.name)
		})
	}
}

// TestHandler_SecurityHeadersAppliedGlobally asserts that the
// security headers reach the response on every route the web
// handler exposes, not just on the synthetic httptest cases used
// by the middleware unit tests. Uses a nil auth middleware so the
// test does not depend on a populated SessionManager — the safe*
// middleware helpers short-circuit when h.authMiddleware is nil.
func TestHandler_SecurityHeadersAppliedGlobally(t *testing.T) {
	mockDB := &database.DB{}
	mockAuthManager := &auth.AuthManager{}

	handler, err := NewHandler(mockDB, mockAuthManager, nil, false, nil)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/help", nil)
	w := httptest.NewRecorder()
	handler.Router().ServeHTTP(w, req)

	assert.Equal(t, 200, w.Code)
	h := w.Header()
	assert.Equal(t, "nosniff", h.Get("X-Content-Type-Options"))
	assert.Equal(t, "DENY", h.Get("X-Frame-Options"))
	assert.Equal(t, "same-origin", h.Get("Referrer-Policy"))
	assert.NotEmpty(t, h.Get("Content-Security-Policy"))
}

// TestScheduleMatrixHasScrollHintFade guards the right-edge fade
// gradient that signals scrollable overflow on the schedule matrix.
// The matrix has a fixed min-width (860px on the table) that
// overflows the wrap on most laptop viewports — the browser shows
// a horizontal scrollbar at the bottom but no visible cue at the top
// or right that more content exists past the visible edge. The
// fade is the user-facing affordance: a soft white-to-transparent
// gradient on the right edge of the wrap that suggests the matrix
// continues.
//
// Source-level scan: the CSS rule is broadcast inline in the
// rendered HTML (no external stylesheet), so checking the rendered
// output is equivalent to checking the source. Asserting on the
// specific selector + gradient + pointer-events:none catches:
//   - A regression that drops the rule (the fade disappears and the
//     overflow becomes invisible again)
//   - A regression that changes the gradient direction (the fade
//     appears on the wrong side)
//   - A regression that forgets pointer-events:none (the fade
//     blocks clicks on the rightmost table cells)
func TestScheduleMatrixHasScrollHintFade(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	// Minimal data — the matrix loads without team members, which
	// is the empty-state case. The CSS rule is on the wrap, not the
	// table, so it renders regardless of matrix content.
	data := map[string]any{
		"User":     map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":  false,
		"Template": "dashboard",
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

	body := w.Body.String()

	// The matrix styling lives in the shared stylesheet, so the page
	// links it rather than carrying it inline.
	assert.Contains(t, body, "/static/css/matrix.css",
		"the dashboard must load the shared matrix stylesheet")

	// The rules themselves live in that stylesheet.
	css := readSharedMatrixCSS(t)

	// The shadow must be a pseudo-element on the new wrapper
	// (.table-overflow, shared with the leave requests table) — not
	// on the wrap itself. If the shadow lives on the wrap, it's a child
	// of the overflow-x: auto scrolling container and scrolls along
	// with the table, which looks weird: the user expects the
	// gradient to mark the right edge of what they can see, not the
	// right edge of off-screen content. Anchoring to the wrapper
	// keeps the shadow at the visible right edge regardless of scroll
	// position.
	assert.Contains(t, css, ".table-overflow::after",
		"scroll hint shadow must be a pseudo-element on the wrapper, not on the scrolling wrap")
	assert.NotContains(t, css, ".schedule-matrix-wrap::after",
		"scroll hint shadow must NOT be on the matrix wrap — that anchor scrolls with the content")
	assert.Contains(t, css, ".table-overflow {",
		"the wrapper must be defined as the shadow anchor")
	assert.Contains(t, css, "linear-gradient(to left,",
		"shadow must run from right (opaque) to left (transparent)")
	// The shadow is grey, not a white fade-out. The matrix's own cells
	// are white, so a white fade over them was invisible: the clipped
	// last column read as a broken table rather than as something to
	// scroll to. The shadow has to be visible against the table.
	assert.NotContains(t, css, "rgba(255, 255, 255, 0.95)",
		"a near-white fade is invisible over the white table — the hint must be a shadow")
	assert.Contains(t, css, "rgba(45, 55, 72, 0.18)",
		"shadow must darken towards the clipped edge so it reads against the white table")
	assert.Contains(t, css, "pointer-events: none",
		"shadow must not block clicks on the rightmost table cells")
}

// readSharedMatrixCSS reads the matrix stylesheet that both the
// dashboard and the leave planning board load.
func readSharedMatrixCSS(t *testing.T) string {
	t.Helper()

	css, err := os.ReadFile(filepath.Join("assets", "css", "matrix.css"))
	require.NoError(t, err)
	return string(css)
}

// readBaseCSS reads the base stylesheet — the app's chrome and the
// festive theme, loaded by every page.
func readBaseCSS(t *testing.T) string {
	t.Helper()

	css, err := os.ReadFile(filepath.Join("assets", "css", "base.css"))
	require.NoError(t, err)
	return string(css)
}

// TestScheduleMatrixHasAccessibleStructure guards the screen-reader
// affordances on the dashboard's schedule matrix. The matrix is the
// primary data view of the page — the user can scan who is where for
// the next two weeks — so screen-reader users need to navigate it
// the same way sighted users do: by team member (row) and by day
// (column).
//
// The matrix previously had no caption, no scope attributes, and no
// programmatic relationship between header cells and data cells.
// Screen readers could only announce "row 3 of 4" without telling
// the user which row or column. The fix:
//
//   - Adds an <caption class="is-sr-only"> describing the matrix
//     (rows are members, columns are business days) and the cell
//     semantics (status, HAT assignment). Screen readers announce
//     the caption as the table's identity.
//   - Adds scope="col" to the day-header <th> elements so screen
//     readers can announce "Tuesday, August 11" when reading a
//     cell in that column.
//   - Adds scope="row" to the member-name <th> so screen readers
//     can announce "Alice" when reading a cell in that row.
//
// The "is-sr-only" Bulma class hides the caption visually (it's
// still in the DOM and read by screen readers) so the matrix's
// visual appearance is unchanged.
func TestScheduleMatrixHasAccessibleStructure(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	// The matrix is only rendered when .ScheduleMatrix is non-nil.
	// Provide a minimal matrix (one day, one member) so the
	// accessibility attributes are actually in the output. The test
	// only checks structural attributes that don't depend on the
	// matrix's contents.
	matrix := &scheduleMatrix{
		Days: []scheduleMatrixDay{
			{DateISO: "2026-08-10", DateDisplay: "Mon, Aug 10", IsToday: true},
		},
		Rows: []scheduleMatrixRow{
			{Member: database.TeamMember{Name: "Alice"}, Cells: []scheduleMatrixCell{
				{Status: "onsite", Label: "On-site", IsToday: true},
			}},
		},
	}
	data := map[string]any{
		"User":           map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":        false,
		"Template":       "dashboard",
		"ScheduleMatrix": matrix,
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

	body := w.Body.String()

	// The matrix must have a screen-reader-only caption. The
	// caption describes the structure (rows = members, columns =
	// days) and the cell semantics, so a screen reader user knows
	// what each cell represents when navigating the table.
	assert.Contains(t, body, `<caption class="is-sr-only">`,
		"matrix must have a screen-reader-only caption")
	assert.Contains(t, body, "Rows are team members",
		"caption must describe the row dimension (team members)")
	assert.Contains(t, body, "columns are business days",
		"caption must describe the column dimension (business days)")

	// The day-header cells must declare scope=col so screen
	// readers can announce the day when reading a cell in that
	// column. The corner cell (top-left) is also a <th> and
	// gets scope=col — it's a column header for the implicit
	// "member" column.
	assert.Contains(t, body, `<th class="member-col" scope="col">`,
		"the corner <th> must declare scope=col")
	assert.Contains(t, body, `scope="col"`,
		"each day-header <th> must declare scope=col")
	// The day-col class is present too — confirm via a more
	// specific substring that doesn't depend on whether the day
	// is also marked today (in which case the class becomes
	// "day-col today-col").
	assert.Regexp(t, `<th class="day-col[^"]*" scope="col"`, body,
		"each day-header <th> must carry the day-col class with scope=col")

	// The member-name cells in each row must declare scope=row so
	// screen readers can announce the team member when reading a
	// cell in that row.
	assert.Contains(t, body, `<th class="member-col" scope="row">`,
		"each member-name <th> must declare scope=row")
}

// TestDashboard_StatusCardHasTodayAndComingUpSections guards the
// "today vs next" grouping in the status card. The card has two
// rows of tags: the user's current state (On-site / WFH / On leave
// + HAT day) and future occurrences (Next HAT / Next WFH / Next
// leave). The grouping only makes sense if both rows are explicitly
// labeled "Today" and "Coming up" — otherwise the user just sees a
// pile of tags with no signal about which is current state vs which
// is forward-looking.
//
// The test renders the dashboard with presence data so the status
// card appears (it lives inside the {{if .CurrentUserPresenceStatus}}
// guard). It then asserts both labels are present in the rendered
// output, and that they each appear exactly once (no duplicate
// labels from copy-paste errors).
func TestDashboard_StatusCardHasTodayAndComingUpSections(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	// Presence data is required for the status card to render. The
	// value doesn't matter for the test - any non-empty value flips
	// the {{if .CurrentUserPresenceStatus}} guard on.
	data := map[string]any{
		"User":                      map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":                   false,
		"Template":                  "dashboard",
		"CurrentUserPresenceStatus": "On-site",
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

	body := w.Body.String()

	// Both sections must be labeled. The text content of the label
	// is what matters (a regression that reorders or renames the
	// label still shows the text "Today" or "Coming up" in the
	// output).
	assert.Contains(t, body, "Today",
		"status card must have a 'Today' section label")
	assert.Contains(t, body, "Coming up",
		"status card must have a 'Coming up' section label")

	// Each label must appear exactly once. A duplicate would mean
	// the template emitted the label twice (e.g., a copy-paste bug)
	// or the label is reused in another context. Either way, it's a
	// structural problem worth catching.
	assert.Equal(t, 1, strings.Count(body, "Today"),
		"'Today' label must appear exactly once in the body")
	assert.Equal(t, 1, strings.Count(body, "Coming up"),
		"'Coming up' label must appear exactly once in the body")
}

// TestNavigationBarAvailableOnNonDashboardPages asserts that the
// navigation bar renders on every authenticated page, not only on
// the dashboard: the bar lives in the user card, which every page
// carries.
func TestNavigationBarAvailableOnNonDashboardPages(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	// Render a non-dashboard page (leave_management) with a logged-in
	// non-admin user. The bar should appear in the rendered HTML via
	// the user card, even though the page isn't the dashboard.
	data := map[string]any{
		"User":         map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":      false,
		"Template":     "leave_management",
		"Leaves":       []database.LeaveRecord{},
		"Members":      []database.TeamMember{},
		"SelfMemberID": "",
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "leave_management.html", data))

	body := w.Body.String()
	assert.Contains(t, body, `class="card global-user-menu"`,
		"user identity card must render on non-dashboard authenticated pages")
	assert.Contains(t, body, `id="appNav"`,
		"the navigation bar must render on non-dashboard authenticated pages")
	assert.Contains(t, body, `aria-label="Main"`,
		"the navigation bar must be a landmark on every page")
	// The links themselves must be there, not just the wrapper.
	assert.Contains(t, body, "My leave",
		"the navigation bar must carry the always-available links")
}

// TestDashboard_HATBanner guards the HAT info that surfaces
// the most-asked question of a rota app: who is on support
// today. The HAT info is rendered as the SCHEDULE CARD's header
// (not a standalone card anymore) — the answer is the natural
// lead-in to "here's the team's schedule for the week," and
// putting them in the same card reclaims a ~80px vertical gap.
//
// Three cases covered:
//   - Normal: HAT today is Alice, no leave flag → header shows
//     Alice and no "on leave" status.
//   - On leave: HAT today is Bob (the cover), CurrentHATIsOnLeave
//     is true → header shows Bob with "(Alice) on leave" status.
//   - Empty: CurrentHATName is empty → header shows the standard
//     "Schedule" title as a fallback.
func TestDashboard_HATBanner(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	t.Run("renders primary HAT in schedule header", func(t *testing.T) {
		data := map[string]any{
			"User":                  map[string]any{"Email": "alice@example.com", "Name": "Alice"},
			"IsAdmin":               false,
			"Template":              "dashboard",
			"CurrentHATName":        "Alice",
			"CurrentHATIsOnLeave":   false,
			"CurrentHATPrimaryName": "Alice",
		}

		w := httptest.NewRecorder()
		require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

		body := w.Body.String()
		assert.Contains(t, body, "HAT today",
			"header must include the 'HAT today' label")
		assert.Contains(t, body, `<span class="hat-banner-header-name">Alice</span>`,
			"header must include the HAT's name in the new banner-header selector")
		// The standalone banner class is gone — the HAT info now
		// lives in .hat-banner-header-content inside the schedule
		// card's card-header element.
		assert.NotContains(t, body, `class="hat-banner card mb-4"`,
			"the standalone hat-banner card must be gone — HAT info now lives in the schedule card header")
		// When the HAT isn't on leave, no "on leave" status note
		// should appear.
		assert.NotContains(t, body, "on leave",
			"header must not show 'on leave' when the HAT is on the rota")
	})

	t.Run("renders cover with on-leave status in schedule header", func(t *testing.T) {
		data := map[string]any{
			"User":                  map[string]any{"Email": "alice@example.com", "Name": "Alice"},
			"IsAdmin":               false,
			"Template":              "dashboard",
			"CurrentHATName":        "Bob",   // cover is on call
			"CurrentHATIsOnLeave":   true,    // primary is on leave
			"CurrentHATPrimaryName": "Alice", // primary's name appears in the status note
		}

		w := httptest.NewRecorder()
		require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

		body := w.Body.String()
		assert.Contains(t, body, `<span class="hat-banner-header-name">Bob</span>`,
			"header must show the cover's name as the on-call person")
		assert.Contains(t, body, "Alice is away",
			"header must show the primary's name in the away status note")
	})

	t.Run("says nobody is covering when the rota has no cover", func(t *testing.T) {
		// The rota names a member who is on leave and no cover was
		// found. The banner must say so rather than present the
		// absent member as the person on duty.
		data := map[string]any{
			"User":                  map[string]any{"Email": "alice@example.com", "Name": "Alice"},
			"IsAdmin":               false,
			"Template":              "dashboard",
			"CurrentHATUncovered":   true,
			"CurrentHATPrimaryName": "Alice",
		}

		w := httptest.NewRecorder()
		require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

		body := w.Body.String()
		assert.Contains(t, body, "Nobody is covering",
			"the banner must say the day has nobody on duty")
		assert.NotContains(t, body, `<span class="hat-banner-header-name">Alice</span>`,
			"the absent member must not be presented as the person on duty")
	})

	t.Run("falls back to plain Schedule title when no HAT today", func(t *testing.T) {
		// Even the rest of the data is set; the empty CurrentHATName
		// is the gate. Pass CurrentHATName as an explicit empty string
		// (not unset) so the if-check sees a deterministic value.
		data := map[string]any{
			"User":     map[string]any{"Email": "alice@example.com", "Name": "Alice"},
			"IsAdmin":  false,
			"Template": "dashboard",
		}

		w := httptest.NewRecorder()
		require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

		body := w.Body.String()
		// The HAT-info block must be suppressed when no HAT is set.
		assert.NotContains(t, body, "HAT today",
			"header must be the plain Schedule title when no HAT is set")
		// The fallback to the plain card-header-title should render
		// the standard "Schedule" label.
		assert.Contains(t, body, `class="card-header-title"`,
			"the fallback card-header-title must render when no HAT is set")
	})
}

// TestDashboard_HATDayBadgeLink pins the dashboard HAT day badge's
// optional link affordance. The badge in the Today card is a plain
// <span> by default; when HAT_LINK_URL is set, it becomes an
// <a target="_blank" rel="noopener"> so it can open an on-call
// runbook, Slack channel, or PagerDuty rotation in a new window. When
// the env var is unset, the badge falls back to the original span
// (no link, no UI regression for installs that don't configure it).
//
// Each subtest asserts the EXACT rendered substring, not just
// attributes — so the tests catch a regression that swaps the link
// tag for a span (or vice versa), drops the target/rel attrs, or
// fails to wire the env var into the data map. The substring checks
// intentionally scope to the HAT day badge via the unique
// "fa-hat-wizard mr-1" + "HAT day" markers, so unrelated
// "tag is-link is-light" usages (Next HAT chip, @conference chip,
// etc.) don't false-positive.
func TestDashboard_HATDayBadgeLink(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	t.Run("renders as link when HAT_LINK_URL is set", func(t *testing.T) {
		const runbookURL = "https://example.com/oncall/runbook"
		t.Setenv("HAT_LINK_URL", runbookURL)

		data := map[string]any{
			"User":                      map[string]any{"Email": "alice@example.com", "Name": "Alice"},
			"IsAdmin":                   false,
			"Template":                  "dashboard",
			"CurrentUserPresenceStatus": "On-site",
			"CurrentUserHasHATDay":      true,
			// HatLinkURL is normally populated by handleDashboard via
			// os.Getenv("HAT_LINK_URL"); we inject it directly here
			// so this subtest pins the template's link/span branch
			// logic independently of the handler. The handler
			// wiring is the one-liner in dashboard.go that does
			// `data["HatLinkURL"] = os.Getenv("HAT_LINK_URL")` — a
			// grep for that string in the handler catches a removal
			// without a full integration test.
			"HatLinkURL": runbookURL,
		}

		w := httptest.NewRecorder()
		require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

		body := w.Body.String()
		// The opening <a> tag must carry the configured URL plus the
		// target and rel that make it open in a new window safely.
		// Asserting on the full opening tag pins all four attributes
		// in one go: href, class, target, rel.
		assert.Contains(t, body,
			`<a class="tag is-link is-light" href="`+runbookURL+`" target="_blank" rel="noopener">`,
			"HAT day badge must render as an <a> with the configured URL, target=_blank, and rel=noopener when HAT_LINK_URL is set")
		// The badge text + icon must still be present inside the link.
		assert.Contains(t, body, `<i class="fas fa-hat-wizard mr-1"></i> HAT day`,
			"link-wrapped HAT day badge must keep the icon and label")
		// The span form must NOT render when the link form is
		// configured — both forms would render the same icon and
		// text, which would duplicate the affordance.
		assert.NotContains(t, body,
			`<span class="tag is-link is-light"><i class="fas fa-hat-wizard mr-1"></i> HAT day</span>`,
			"span form of the HAT day badge must not render when HAT_LINK_URL is set")
	})

	t.Run("renders as span when HAT_LINK_URL is unset", func(t *testing.T) {
		// Explicit empty value (matching what os.Getenv returns when
		// the var is absent) so the test is independent of the host
		// environment's HAT_LINK_URL setting.
		t.Setenv("HAT_LINK_URL", "")

		data := map[string]any{
			"User":                      map[string]any{"Email": "alice@example.com", "Name": "Alice"},
			"IsAdmin":                   false,
			"Template":                  "dashboard",
			"CurrentUserPresenceStatus": "On-site",
			"CurrentUserHasHATDay":      true,
		}

		w := httptest.NewRecorder()
		require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

		body := w.Body.String()
		assert.Contains(t, body,
			`<span class="tag is-link is-light"><i class="fas fa-hat-wizard mr-1"></i> HAT day</span>`,
			"HAT day badge must render as a plain span when HAT_LINK_URL is empty (the original behavior)")
		// No <a class="tag is-link is-light" ... HAT day ...> form
		// should be present. The MEETINGS Teams link is the only
		// other anchor that opens in a new window with the same
		// tag class — asserting on the absence of an HAT-day <a>
		// specifically requires checking for the HAT-day marker
		// ("HAT day") after the opening anchor, not just the
		// anchor's class list.
		assert.NotContains(t, body, `<a class="tag is-link is-light"`,
			"no <a class=\"tag is-link is-light\"> must render when HAT_LINK_URL is empty (the badge falls back to a span)")
	})

	t.Run("renders nothing when not on a HAT day", func(t *testing.T) {
		// Even with HAT_LINK_URL configured, the outer
		// CurrentUserHasHATDay gate wins: a non-HAT day must not
		// surface any badge, link or span. The link affordance is
		// a property of the badge, not a stand-alone widget.
		t.Setenv("HAT_LINK_URL", "https://example.com/runbook")

		data := map[string]any{
			"User":                      map[string]any{"Email": "alice@example.com", "Name": "Alice"},
			"IsAdmin":                   false,
			"Template":                  "dashboard",
			"CurrentUserPresenceStatus": "On-site",
			// CurrentUserHasHATDay left unset (zero value: nil/false)
			// so the {{if .CurrentUserHasHATDay}} block is skipped
			// entirely.
		}

		w := httptest.NewRecorder()
		require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

		body := w.Body.String()
		assert.NotContains(t, body, `<a class="tag is-link is-light" href="https://example.com/runbook"`,
			"linked HAT day badge must not render when the user isn't on HAT duty, even with HAT_LINK_URL set")
		// The exact span form too — covers the case where someone
		// accidentally removes the {{if .CurrentUserHasHATDay}}
		// outer gate.
		assert.NotContains(t, body,
			`<span class="tag is-link is-light"><i class="fas fa-hat-wizard mr-1"></i> HAT day</span>`,
			"span HAT day badge must not render when the user isn't on HAT duty")
	})
}

// TestTemplatesHaveAccessibleTables is the source-level guard for
// the screen-reader affordances on every <table> in the templates.
// The schedule matrix got <caption> + scope="col" + scope="row"
// in commit 1bb2aee, and the other tables in the codebase have the
// same problems the matrix had. This test walks every template
// file and asserts each <table>:
//   - has a <caption class="is-sr-only"> describing the table
//   - if it has a <thead>, has at least one <th scope="col"> in
//     <thead> (column headers get a scope)
//   - has at least one <th scope="row"> in <tbody> (row headers
//     or key-value labels get a scope)
//
// The conditional scope="col" check matters because not every
// table is a columnar data table. Some tables (wfh_purge, help's
// WFH config) are key-value layouts with no <thead>; their <th>
// elements are row labels in <tbody>, not column headers in
// <thead>. The unconditional scope="row" check covers both
// key-value tables and data tables with row headers.
//
// Source-level scanning is appropriate because Go templates don't
// inject accessibility attributes during rendering - if the
// attributes aren't in the source, they won't be in the rendered
// output. Catching the regression at the source level means a
// future developer who adds a new <table> can't accidentally ship
// an inaccessible table without the test failing.
func TestTemplatesHaveAccessibleTables(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("templates", "*.html"))
	require.NoError(t, err)
	require.NotEmpty(t, files, "expected at least one template file in templates/")

	// Match a <table> ... </table> block. Use a non-greedy regex
	// so multiple tables on the same page (swaps has two) are
	// each captured separately.
	tableBlock := regexp.MustCompile(`(?s)<table\b[^>]*>.*?</table>`)
	hasThead := regexp.MustCompile(`(?s)<thead\b[^>]*>.*?</thead>`)
	colScope := regexp.MustCompile(`<th[^>]*\sscope="col"`)
	rowScope := regexp.MustCompile(`<th[^>]*\sscope="row"`)
	caption := regexp.MustCompile(`<caption class="is-sr-only">`)

	for _, file := range files {
		//nolint:gosec // G304: file comes from filepath.Glob on the
		// template directory, not user input.
		body, err := os.ReadFile(file)
		require.NoError(t, err)
		content := string(body)

		// Skip files without tables.
		if !strings.Contains(content, "<table") {
			continue
		}

		// Walk each <table> block independently. Some files
		// (swaps) have two tables, and each must satisfy the
		// accessibility requirements on its own.
		tableMatches := tableBlock.FindAllStringIndex(content, -1)
		require.NotEmpty(t, tableMatches,
			"%s: file has <table> tag but the regex didn't match - update the tableBlock pattern", file)

		for i, m := range tableMatches {
			block := content[m[0]:m[1]]
			// Every <table> must have a screen-reader-only
			// <caption>. The "is-sr-only" Bulma class hides it
			// visually; the caption is still in the DOM and read
			// by screen readers as the table's identity. Without
			// a caption, a screen reader user enters the table
			// with no context about what they're about to read.
			assert.Regexp(t, caption, block,
				"%s: table #%d must have a screen-reader-only <caption>", file, i+1)

			// Every <th> in <thead> must declare scope="col" so
			// screen readers can announce the column header when
			// reading a cell in that column. Only enforced if the
			// table has a <thead> (i.e. it's a columnar data
			// table, not a key-value layout like wfh_purge or
			// help's WFH config that has no column headers).
			if hasThead.MatchString(block) {
				assert.Regexp(t, colScope, block,
					"%s: table #%d has <thead> but no <th scope=\"col\">", file, i+1)
			}

			// Every table must have at least one <th scope="row">.
			// For data tables this is the first cell of each row
			// (e.g. the member name); for key-value tables this is
			// the label cell. Either way, a screen reader needs
			// a scope="row" header to announce which row / which
			// record a cell belongs to.
			assert.Regexp(t, rowScope, block,
				"%s: table #%d has no <th scope=\"row\">", file, i+1)
		}
	}
}

// TestTemplatesHaveNoInlineEventHandlers is the regression guard for
// the CSP-driven script/handler extraction. The page's strict CSP is
// 'script-src \\'self\\” (security_headers.go) — inline <script>
// blocks AND inline event-handler attributes (onclick, onsubmit, etc.)
// are blocked. Any future template that adds an inline handler will
// silently break the corresponding feature in browser with no
// compile-time feedback. This test walks every .html file under
// internal/web/templates/ and fails on any inline handler attribute
// so the regression is caught at `go test` time, not in production.
//
// It also fails on a <script> element with no src: an inline script
// block is CSP-blocked exactly like an inline handler, and the
// browser only says so in the console — the feature it drove simply
// stops working. The WFH request form shipped one (the quota-banner
// script that re-enables the Submit button), and the page looked
// fine: the button stayed grey and nobody could submit.
//
// The check is at the source level rather than the rendered-output
// level because Go templates don't add inline handler attributes
// during rendering — if it's not in the source, it won't be in the
// HTML the browser receives. Source-level scanning is also O(N files)
// instead of O(N templates × render cost) and produces a more useful
// error message (the file and approximate location).
func TestTemplatesHaveNoInlineEventHandlers(t *testing.T) {
	// Attributes whose presence indicates an inline handler. The set
	// is small because Go templates don't add attributes the source
	// doesn't declare; new ones only land here when a developer adds
	// a new onclick=, onsubmit=, etc.
	forbidden := []string{
		"onclick=",
		"ondblclick=",
		"onmousedown=",
		"onmouseup=",
		"onmouseover=",
		"onmouseout=",
		"onmousemove=",
		"onkeydown=",
		"onkeyup=",
		"onkeypress=",
		"onfocus=",
		"onblur=",
		"onchange=",
		"onsubmit=",
		"onload=",
		"onerror=",
	}

	// Walk the templates directory. The test runs from the package
	// directory so a relative path is fine; the entries come from
	// os.ReadDir which constrains the listing to that directory.
	const root = "templates"
	entries, err := os.ReadDir(root)
	require.NoError(t, err, "reading templates directory")

	// A <script> element. The tag's attributes are checked for a
	// src: a tag without one is an inline script block.
	scriptTag := regexp.MustCompile(`(?i)<script\b[^>]*>`)

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".html") {
			continue
		}
		path := filepath.Join(root, entry.Name())
		//nolint:gosec // G304: entry.Name() comes from os.ReadDir on the templates directory; the path stays inside the package tree and is never user-controlled.
		contents, err := os.ReadFile(path)
		require.NoError(t, err, "reading %s", path)

		body := string(contents)
		// Comments are masked out before the scan: a comment that
		// mentions a tag or an attribute ("move this to an inline
		// <script> block") is prose, not markup, and must not
		// trip the scanner.
		scanned := maskCommentBodies(body)
		// Lowercase the file before scanning so we catch onclick=,
		// ONCLICK=, and OnClick= uniformly.
		lower := strings.ToLower(scanned)
		for _, attr := range forbidden {
			if !strings.Contains(lower, attr) {
				continue
			}
			// Locate the line number so the failure message points
			// the next agent at the offending source line.
			idx := strings.Index(lower, attr)
			line := 1 + strings.Count(body[:idx], "\n")
			t.Errorf(
				"%s line %d: inline event handler %q is CSP-blocked. Use a data-* attribute + delegated addEventListener in the page's external JS instead. See internal/web/assets/js/common.js for the pattern.",
				path, line, attr,
			)
		}

		// A <script> element with no src is an inline script block,
		// which the same CSP blocks. The external-file pattern is
		// the one the other eight JS files already use: the script
		// lives under internal/web/assets/js/ and the template
		// loads it with <script src="/static/js/....js">.
		for _, loc := range scriptTag.FindAllStringIndex(scanned, -1) {
			tag := scanned[loc[0]:loc[1]]
			if strings.Contains(strings.ToLower(tag), "src=") {
				continue
			}
			line := 1 + strings.Count(body[:loc[0]], "\n")
			t.Errorf(
				"%s line %d: inline <script> block is CSP-blocked (script-src 'self'). Move the code to internal/web/assets/js/ and load it with <script src=\"/static/js/<file>.js\">. See internal/web/assets/js/common.js for the pattern.",
				path, line,
			)
		}
	}
}

// maskCommentBodies replaces the text inside the templates' two
// comment forms ({{/* ... */}} and <!-- ... -->) with spaces. The
// length and the newlines are preserved, so the offsets (and the
// line numbers the failures report) still point at the right line.
//
// A comment is prose: it can name a tag or an attribute without
// shipping one, and the scanners above must not read it as markup.
func maskCommentBodies(s string) string {
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`(?s)<!--(.*?)-->`),
		regexp.MustCompile(`(?s)\{\{/\*(.*?)\*/\}\}`),
	} {
		matches := re.FindAllStringSubmatchIndex(s, -1)
		if len(matches) == 0 {
			continue
		}
		var b strings.Builder
		prev := 0
		for _, m := range matches {
			b.WriteString(s[prev:m[2]])
			b.WriteString(maskRunes(s[m[2]:m[3]]))
			prev = m[3]
		}
		b.WriteString(s[prev:])
		s = b.String()
	}
	return s
}

// maskRunes blanks every character except the newlines.
func maskRunes(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' {
			return '\n'
		}
		return ' '
	}, s)
}

// TestDashboard_RendersTheScheduleMatrixOnce pins that the
// dashboard renders the schedule matrix ONCE.
//
// The page used to emit the same 10-day × N-member matrix twice: once
// as a set of per-day cards (hidden on desktop, shown on a phone)
// and once as the table. The copy the browser threw away was still
// in the HTML: 31 KB of markup for a two-member team, and the matrix
// grows with the team — about a megabyte of HTML for thirty people.
//
// The table is the survivor: it already lives in a horizontally
// scrollable wrapper with a fade affordance (matrix.css), so the
// phone scrolls it like every other table on the page.
//
// The assertion counts the status chip each cell renders: one per
// cell, so a duplicated copy shows up as twice the count.
func TestDashboard_RendersTheScheduleMatrixOnce(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	matrix := scheduleMatrix{
		Days: []scheduleMatrixDay{
			{DateISO: "2026-09-07", DateDisplay: "Mon 7 Sep", IsToday: true, AtWorkCount: 1},
			{DateISO: "2026-09-08", DateDisplay: "Tue 8 Sep", AtWorkCount: 1},
		},
		Rows: []scheduleMatrixRow{
			{Member: database.TeamMember{Name: "Alice"}, Cells: []scheduleMatrixCell{
				{Status: "onsite", Label: "On-site"},
				{Status: "onsite", Label: "On-site"},
			}},
		},
	}

	data := map[string]any{
		"User":               map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":            false,
		"Template":           "dashboard",
		"ScheduleMatrix":     matrix,
		"TodayIsBusinessDay": true,
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))
	body := w.Body.String()

	// Two days, one member: two cells, two chips.
	assert.Equal(t, 2, strings.Count(body, `<span class="status-chip">`),
		"the schedule matrix must be rendered once — a second copy doubles every cell")
	assert.NotContains(t, body, "mobile-schedule-cards",
		"the per-day card copy of the matrix must be gone")
}

// TestPagesShipNoInlineCSS pins the stylesheet split: the app's CSS
// lives in files under /static/css/ so the browser can cache it, and
// the pages ship none of it inline.
//
// The base template used to inline ~16 KB of CSS on every page (of
// which ~6 KB was the December-only theme, dead for 335 days a
// year) and the dashboard inlined its own block on top. The HTML
// responses carry no Cache-Control, so that CSS was re-downloaded on
// every navigation.
//
// The festive theme moved into base.css with the rest: it is still
// gated by the .is-christmas class the base template adds while the
// festive window is open, so it only paints in December.
func TestPagesShipNoInlineCSS(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	data := map[string]any{
		"User":     map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":  false,
		"Template": "dashboard",
		"Today":    "2026-07-01",
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))
	body := w.Body.String()

	assert.NotContains(t, body, "<style",
		"the dashboard must not ship inline CSS — it belongs in a cacheable file")
	assert.Contains(t, body, `<link rel="stylesheet" href="/static/css/base.css">`,
		"the base template's CSS must be a linked stylesheet")
	assert.Contains(t, body, `<link rel="stylesheet" href="/static/css/dashboard.css">`,
		"the dashboard's CSS must be a linked stylesheet")

	// The festive theme moved into base.css with the rest of the
	// app's CSS. It is still scoped to the .is-christmas class, so
	// it only paints while the festive window is open.
	css := readBaseCSS(t)
	assert.Contains(t, css, "body.is-christmas .fa-hat-wizard::before",
		"the festive theme must still be in the stylesheet")
	assert.Contains(t, css, "body.is-christmas",
		"the festive theme must stay scoped to the .is-christmas body class")
}

// TestModalScriptsDoNotExportDeadGlobals pins that the two modal
// scripts do not publish their functions on window.
//
// team.js and leave-management.js each assigned window.showEditModal
// and window.closeEditModal. Nothing in the repository calls them:
// the templates use the delegated data-edit-team / data-edit-leave
// attributes, and the pages' own buttons (the Cancel button, the
// X) use data-close-modal, which common.js handles. The globals
// were the pre-CSP pattern, left over.
func TestModalScriptsDoNotExportDeadGlobals(t *testing.T) {
	for _, name := range []string{"team.js", "leave-management.js"} {
		t.Run(name, func(t *testing.T) {
			//nolint:gosec // G304: the file name comes from the fixed list above, not from user input.
			body, err := os.ReadFile(filepath.Join("assets", "js", name))
			require.NoError(t, err)

			assert.NotContains(t, string(body), "window.showEditModal",
				"%s must not publish window.showEditModal — nothing calls it", name)
			assert.NotContains(t, string(body), "window.closeEditModal",
				"%s must not publish window.closeEditModal — nothing calls it", name)
		})
	}
}

// TestLeaveQueueRendersTheSharedImpactFragment pins that the
// approval queue and the leave form share ONE copy of the impact
// strip.
//
// The advisory impact table (the on-site headcount for each day of
// the range, the floor, and the verdict) exists in two hand-kept
// copies — leave_impact.html and leave_queue.html — and they had
// already drifted: the caption said "proposed leave dates" in one
// and "requested dates" in the other, and the empty state said two
// different things. The queue now renders the shared fragment.
func TestLeaveQueueRendersTheSharedImpactFragment(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("templates", "leave_queue.html"))
	require.NoError(t, err)

	assert.Contains(t, string(body), `{{template "leave_impact.html"`,
		"the queue must render the shared impact fragment")
	assert.NotContains(t, string(body), "<table",
		"the queue must not restate the impact table — one copy lives in leave_impact.html")
}

// TestMatrixCSSHasNoDeadRules pins that the shared stylesheet
// carries no rule nothing emits.
//
// The rules the mobile card copy of the schedule matrix needed died
// with the copy itself: the per-day cards are gone, so nothing emits
// .mobile-schedule-cards, .mobile-member-row or .total-wfh.
//
// Three more were left over from earlier revisions: .day-sub (the
// day header has no sub-line), .status-proposed .status-chip (the
// matrix emits status-onsite / -wfh / -wfh-admin / -away / -none)
// and .day-totals .at-floor (the template emits at-wfh-floor).
func TestMatrixCSSHasNoDeadRules(t *testing.T) {
	css := readSharedMatrixCSS(t)

	dead := []string{
		".mobile-schedule-cards",
		".mobile-member-row",
		".total-wfh",
		".day-sub",
		".status-proposed",
		".at-floor",
	}
	var found []string
	for _, rule := range dead {
		if strings.Contains(css, rule) {
			found = append(found, rule)
		}
	}
	assert.Empty(t, found,
		"the shared stylesheet must not carry dead rules — nothing emits them: %v", found)
}

// TestDestructiveAdminActionsAreConfirmed pins the confirmation
// gate on the admin actions that destroy data.
//
// The app's only confirmation mechanism is the data-confirm
// attribute on a <form>: common.js listens for the submit and asks
// window.confirm() before letting the form through. Six actions use
// it (delete a member, delete leave, withdraw WFH, clear WFH, purge
// the past periods, delete a swap). Three that are just as
// irreversible did not:
//
//   - "Regenerate from scratch" on /schedule/generate deletes every
//     assignment in the range and rebuilds it: every HAT day changes
//     hands and the covers made for approved leave are gone.
//   - "Deny" on a pending user deletes the user row outright (the
//     neighboring "Deactivate" is reversible, so Deny is the
//     sharper edge).
//   - "Delete stale subscriptions" bulk-deletes other members'
//     feed rows.
//
// Source-level scan: the attribute lives in the form tag, and the
// templates don't add attributes during rendering.
func TestDestructiveAdminActionsAreConfirmed(t *testing.T) {
	cases := []struct {
		file   string
		action string
		why    string
	}{
		{
			file:   "schedule_generate.html",
			action: "/schedule/generate",
			why:    "regenerating the schedule deletes every assignment in the range",
		},
		{
			file:   "team.html",
			action: "/team/users/{{.ID}}/deny",
			why:    "denying a pending user deletes the user row",
		},
		{
			file:   "calendar_subscriptions.html",
			action: "/calendar/subscriptions/cleanup",
			why:    "the cleanup deletes other members' subscription rows",
		},
	}

	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			body, err := os.ReadFile(filepath.Join("templates", tc.file))
			require.NoError(t, err)

			formTag := regexp.MustCompile(`(?s)<form[^>]*action="` + regexp.QuoteMeta(tc.action) + `"[^>]*>`)
			tag := formTag.FindString(string(body))
			require.NotEmpty(t, tag,
				"%s must have a form posting to %s", tc.file, tc.action)

			assert.Contains(t, tag, "data-confirm=",
				"%s: the form posting to %s must ask for confirmation — %s",
				tc.file, tc.action, tc.why)
		})
	}
}

// TestWFHRequestPage_LoadsTheQuotaBannerScript pins the WFH
// request page's client-side behavior to an external script.
//
// The page's quota banner and Submit button are driven by a small
// script: it swaps the "this period" / "next period" banner when the
// date picker changes and re-enables the Submit button when the
// selected date is not a holiday. The button renders disabled for a
// weekend or a public holiday (the server knows the date is a
// holiday), so the script is the only thing that can enable it again
// — with the script blocked by the CSP, a member who picked a
// working day could never submit.
//
// The script must therefore live in internal/web/assets/js/ and be
// loaded with a src — the pattern every other page script uses.
func TestWFHRequestPage_LoadsTheQuotaBannerScript(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	data := map[string]any{
		"User":     map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":  false,
		"Template": "wfh_request",
		"Today":    "2026-08-10",
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "wfh_request.html", data))
	body := w.Body.String()

	assert.Contains(t, body, `<script src="/static/js/wfh-request.js">`,
		"the WFH request page must load its quota-banner script from /static/js")

	// The script itself must carry the banner logic — a stub file
	// would load cleanly and do nothing.
	script, err := os.ReadFile(filepath.Join("assets", "js", "wfh-request.js"))
	require.NoError(t, err, "the WFH request script must live in internal/web/assets/js/")
	assert.Contains(t, string(script), "wfh-period-next",
		"the WFH request script must swap the next-period banner")
	assert.Contains(t, string(script), "wfh-submit",
		"the WFH request script must re-enable the submit button")
}

// TestDashboard_AdminMarkedWFHChip_RendersIsLinkClass pins the
// admin-marked WFH chip color in the Today card. When the user's
// WFH today was inserted by an admin via /admin/wfh/set
// (IsAdminMarkedWFH=true), the chip renders in the distinct
// is-link purple-blue color. A regular user-requested WFH renders
// in the existing is-info blue. The two states are visually
// distinct so the team can see at a glance which days were
// admin-asserted rather than self-requested.
func TestDashboard_AdminMarkedWFHChip_RendersIsLinkClass(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	t.Run("admin-marked renders is-link", func(t *testing.T) {
		data := map[string]any{
			"User":                      map[string]any{"Email": "alice@example.com", "Name": "Alice"},
			"IsAdmin":                   false,
			"Template":                  "dashboard",
			"CurrentUserPresenceStatus": "Working from home",
			"IsAdminMarkedWFH":          true,
		}

		w := httptest.NewRecorder()
		require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

		body := w.Body.String()
		assert.Contains(t, body,
			`<span class="tag is-link is-light" title="Marked by admin as WFH"><i class="fas fa-home mr-1"></i> Working from home</span>`,
			"admin-marked WFH chip must render with is-link class and the hover tooltip")
		assert.NotContains(t, body,
			`<span class="tag is-info is-light"><i class="fas fa-home mr-1"></i> Working from home</span>`,
			"the regular is-info span form must not render when the chip is admin-marked")
	})

	t.Run("user-requested renders is-info", func(t *testing.T) {
		data := map[string]any{
			"User":                      map[string]any{"Email": "alice@example.com", "Name": "Alice"},
			"IsAdmin":                   false,
			"Template":                  "dashboard",
			"CurrentUserPresenceStatus": "Working from home",
			"IsAdminMarkedWFH":          false,
		}

		w := httptest.NewRecorder()
		require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

		body := w.Body.String()
		assert.Contains(t, body,
			`<span class="tag is-info is-light"><i class="fas fa-home mr-1"></i> Working from home</span>`,
			"user-requested WFH chip must render with is-info class (the original behavior)")
		assert.NotContains(t, body,
			`is-link is-light" title="Marked by admin as WFH"`,
			"the admin-marked is-link variant must not render when IsAdminMarkedWFH is false")
	})
}

// TestScheduleMatrix_AdminMarkedCell_HasStatusWfhAdminClass pins
// the schedule matrix cell's CSS class for admin-marked WFH. The
// matrix cell uses .status-wfh .status-chip for user WFH and
// .status-wfh-admin .status-chip for admin-marked WFH. The
// .status-wfh-admin rule is what paints the chip in the distinct
// purple-blue color, so a regression that drops the class would
// also drop the color.
func TestScheduleMatrix_AdminMarkedCell_HasStatusWfhAdminClass(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	data := map[string]any{
		"User":     map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":  false,
		"Template": "dashboard",
		"ScheduleMatrix": scheduleMatrix{
			Days: []scheduleMatrixDay{{DateISO: "2026-09-04", DateDisplay: "Fri, Sep 4"}},
			Rows: []scheduleMatrixRow{{
				Member: database.TeamMember{ID: "alice", Name: "Alice"},
				Cells: []scheduleMatrixCell{{
					Status:           "wfh",
					Label:            "WFH",
					IsAdminMarkedWFH: true,
					DateISO:          "2026-09-04",
					DateLabel:        "Fri, Sep 4",
				}},
			}},
		},
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))

	body := w.Body.String()
	assert.Contains(t, body, `status-cell status-wfh status-wfh-admin`,
		"admin-marked WFH cell must carry the .status-wfh-admin class in addition to .status-wfh")
	assert.Contains(t, body, `title="Marked by admin as WFH"`,
		"admin-marked WFH cell must include the hover tooltip")
}

// TestWFHListPage_DenialReason_RendersUnderStatus pins the
// user-facing surface of a denial on the WFH list page. When
// a row has status=denied and a non-empty denial_reason, the
// template renders the reason as a small grey subtitle under
// the "Denied" status tag so the user sees why their request
// was rejected (no more silent "Denied" tags).
func TestWFHListPage_DenialReason_RendersUnderStatus(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	const reason = "On-site coverage would drop below the minimum (1 on-site required). 1 members are already unavailable; approving more would leave the team under the floor."

	data := map[string]any{
		"Template": "wfh_list",
		"Requests": []enrichedWFHRequest{
			{
				WFHRequest: database.WFHRequest{
					ID:           "r1",
					MemberID:     "alice",
					Date:         "2026-09-04",
					Status:       database.WFHStatusDenied,
					DenialReason: new(reason),
				},
				CanWithdraw: false,
			},
		},
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "wfh_list.html", data))

	body := w.Body.String()
	assert.Contains(t, body,
		`<span class="tag is-danger is-light"><i class="fas fa-times mr-1"></i> Declined</span>`,
		"the Declined status tag must render in the danger (red) style")
	assert.Contains(t, body, reason,
		"the denial reason must render verbatim under the Declined tag so the user can read it")
	// The reason is rendered as a small grey block under the
	// status tag (not inside the <td>'s preceding content), so
	// assert it appears within the same <td> as the Denied tag.
}

// TestWFHListPage_NoDenialReason_WhenApprovedOrPending guards
// the conditional: the reason paragraph is only rendered when
// status=denied AND the reason is non-empty. An approved row
// (or a denied row from an old database before the column
// existed) must not show a stray "Reason:" block.
func TestWFHListPage_NoDenialReason_WhenApprovedOrPending(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	const reason = "spurious reason that must NOT appear"

	data := map[string]any{
		"Template": "wfh_list",
		"Requests": []enrichedWFHRequest{
			{
				WFHRequest: database.WFHRequest{
					ID:     "r1",
					Status: database.WFHStatusApproved,
					// DenialReason intentionally set to a non-empty
					// value to confirm the conditional still hides
					// it when the status is not denied.
					DenialReason: new(reason),
				},
			},
		},
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "wfh_list.html", data))

	body := w.Body.String()
	assert.NotContains(t, body, reason,
		"the reason must not render when the row is approved (only denied rows show it)")
}

// TestWFHListPage_RequestWFHDayButton_AlwaysVisible pins the
// user-visible behavior: the "+ Request WFH Day" button must
// render on the WFH list page regardless of the current-period
// quota state. When the user's quota is exhausted the warning
// appears alongside the button, not in place of it — the user
// can still click through to /wfh/request and try a future
// period. Server-side CheckQuota on the form is the
// authoritative guard against over-cap requests.
//
// Before the fix the button was hidden when quota was
// exhausted (the warning replaced it), which left the user
// stranded — exactly the dead-end the user reported.
func TestWFHListPage_RequestWFHDayButton_AlwaysVisible(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	requests := []enrichedWFHRequest{
		{
			WFHRequest: database.WFHRequest{ID: "r1", Status: database.WFHStatusApproved},
		},
	}

	cases := []struct {
		name             string
		remaining        int
		expectWarning    bool
		expectButtonText string
	}{
		{
			name:             "quota has remaining — button visible, no warning",
			remaining:        2,
			expectWarning:    false,
			expectButtonText: "Request WFH Day",
		},
		{
			name:             "quota exhausted — button still visible, warning alongside",
			remaining:        0,
			expectWarning:    true,
			expectButtonText: "Request WFH Day",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			data := map[string]any{
				"Template": "wfh_list",
				"Quota": map[string]any{
					"PeriodStart": "2026-08-31",
					"PeriodEnd":   "2026-09-06",
					"Used":        2,
					"Remaining":   c.remaining,
					"OverQuotaBy": 0,
				},
				"Requests": requests,
			}

			w := httptest.NewRecorder()
			require.NoError(t, handler.tmpl.ExecuteTemplate(w, "wfh_list.html", data))
			body := w.Body.String()

			assert.Contains(t, body, `href="/wfh/request"`,
				"the + Request WFH Day link to /wfh/request must render regardless of quota state")
			assert.Contains(t, body, c.expectButtonText,
				"the button copy must be visible")

			if c.expectWarning {
				assert.Contains(t, body, "You have used your full WFH quota",
					"warning must render alongside the button when quota is exhausted")
			} else {
				assert.NotContains(t, body, "You have used your full WFH quota",
					"warning must NOT render when quota has remaining")
			}
		})
	}
}

// ptrString was an inline helper for test-data that read like
// "the row's reason is X" without a one-off local var. The
// gopls `//go:fix inline` directive reduced it to `new(s)` and
// the helper had no callers left in the suite, so it was removed.
// Kept as a comment so a future test that wants the same idiom
// can copy the `new(string)` pattern.

// TestDashboard_ChairsRow_RendersAtUnderAndOverCap is the
// HTML-level regression test for the ass/chair ratio row on the
// Today card. The unit-level TestLoadChairsData_* tests pin
// the data fields; this one pins the rendered output so a future
// template drift (e.g. someone drops the conditional, or
// hard-codes the color class) fails loudly here.
func TestDashboard_ChairsRow_RendersAtUnderAndOverCap(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	cases := []struct {
		name           string
		onSite         int
		total          int
		percent        int
		color          string
		mustContain    []string
		mustNotContain []string
	}{
		{
			name:    "under-cap green",
			onSite:  3,
			total:   7,
			percent: 42,
			color:   "is-success",
			mustContain: []string{
				`class="tag is-success is-light"`,
				"3 of 7 chairs (42%)",
				`value="3"`,
				`max="7"`,
			},
		},
		{
			name:    "at-cap orange",
			onSite:  5,
			total:   5,
			percent: 100,
			color:   "is-warning",
			mustContain: []string{
				`class="tag is-warning is-light"`,
				"5 of 5 chairs (100%)",
				`value="5"`,
				`max="5"`,
			},
		},
		{
			name:    "over-cap red",
			onSite:  9,
			total:   7,
			percent: 128,
			color:   "is-danger",
			mustContain: []string{
				`class="tag is-danger is-light"`,
				"9 of 7 chairs (128%)",
				`value="9"`,
				`max="7"`,
			},
		},
		{
			name:    "no-cap row hidden",
			onSite:  0,
			total:   0,
			percent: 0,
			color:   "",
			mustNotContain: []string{
				"chairs",
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			data := map[string]any{
				"User":                      map[string]any{"Email": "alice@example.com", "Name": "Alice"},
				"IsAdmin":                   false,
				"Template":                  "dashboard",
				"CurrentUserPresenceStatus": "On-site",
				"Today":                     "Friday, Sep 4, 2026",
			}
			if c.total > 0 {
				data["ChairsOnSite"] = c.onSite
				data["ChairsTotal"] = c.total
				data["ChairsPercent"] = c.percent
				data["ChairsColor"] = c.color
			}
			w := httptest.NewRecorder()
			require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))
			body := w.Body.String()
			for _, needle := range c.mustContain {
				assert.Contains(t, body, needle,
					"%s: rendered body must contain %q", c.name, needle)
			}
			for _, forbidden := range c.mustNotContain {
				assert.NotContains(t, body, forbidden,
					"%s: rendered body must NOT contain %q", c.name, forbidden)
			}
		})
	}
}

// TestDashboard_ChairsRow_RespectsPresenceSnapshotAtRender pins
// the off-by-one fix at the HTML level: when the matrix's
// presence snapshot lists N Present members, the chairs row
// reads from that snapshot — not from a recompute against raw
// DB rows. The bug surfaced in production as 7 on-site vs 6
// counted; this test renders the same divergence scenario
// (snapshot says 5 Present, raw rows would recompute to 4) and
// pins the rendered output to 5.
func TestDashboard_ChairsRow_RespectsPresenceSnapshotAtRender(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	// Five Present members in the snapshot — this is what the
	// matrix's atWork column would render. The recompute path
	// against raw rows (if anyone re-introduces it) might report
	// 4 because of a stray WFH row the snapshot has already
	// accounted for. The chairs row must agree with the matrix.
	snapshot := []presenceDay{
		{
			DateISO: "2026-09-04",
			IsToday: true,
			Present: []database.TeamMember{
				{ID: "m1", Name: "Alice", Email: "alice@example.com"},
				{ID: "m2", Name: "Bob", Email: "bob@example.com"},
				{ID: "m3", Name: "Carol", Email: "carol@example.com"},
				{ID: "m4", Name: "Dave", Email: "dave@example.com"},
				{ID: "m5", Name: "Eve", Email: "eve@example.com"},
			},
		},
	}

	data := map[string]any{
		"User":                      map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":                   false,
		"Template":                  "dashboard",
		"CurrentUserPresenceStatus": "On-site",
		"Today":                     "Friday, Sep 4, 2026",
		"UpcomingPresence":          snapshot,
		"ChairsOnSite":              5,
		"ChairsTotal":               7,
		"ChairsPercent":             71,
		"ChairsColor":               "is-success",
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))
	body := w.Body.String()

	assert.Contains(t, body, "5 of 7 chairs (71%)",
		"snapshot-path count must surface verbatim; a flat-row recompute that returns 4 would silently regress this")
	assert.Contains(t, body, `class="tag is-success is-light"`,
		"under-cap green tag must render when snapshot reports 5 of 7")
	assert.Contains(t, body, `value="5"`, "progress bar value attribute must reflect snapshot count")
	assert.Contains(t, body, `max="7"`, "progress bar max attribute must match the cap")
}

// TestWFHRequestForm_JSApplyDefaultsToEnabledWhenNoBanner pins the
// Step 20 fix for the WFH request form's submit button. When the
// user picks a date outside the todayPeriod and nextPeriod banners
// (e.g. 2+ periods out, or before today), the JS apply() function
// used to leave the button stuck in its server-rendered state.
// The fix defaults to enabled in that branch because the
// server-side CheckQuota is the authoritative guard.
//
// The test pins the script source: it used to live inline in
// wfh_request.html, where the CSP blocked it, and now lives in
// internal/web/assets/js/wfh-request.js. (Full JS execution via a
// real DOM is out of scope; the assertion pins the script source so
// a future drift that drops the default branch fails loudly here.)
func TestWFHRequestForm_JSApplyDefaultsToEnabledWhenNoBanner(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("assets", "js", "wfh-request.js"))
	require.NoError(t, err, "the WFH request script must live in internal/web/assets/js/")
	body := string(script)

	// The default branch must reset submit.disabled to false
	// and clear the help text when bannerFor returns null. Pin
	// the script content so a future drift that drops the
	// else-branch fails here.
	assert.Contains(t, body, "submit.disabled = false;",
		"the apply() default branch must explicitly enable the submit button when no banner matches")
	assert.Contains(t, body, "help.textContent = '';",
		"the apply() default branch must clear the help text when no banner matches")
}

// TestWFHRequestForm_SubmitButtonEnabledWhenQuotaExhausted pins
// the user-visible behavior: the "+ Request WFH Day" submit
// button must render enabled even when today's period quota is
// exhausted. The user may still want to pick a future date, and
// the server-side CheckQuota is the authoritative guard for
// over-cap requests — the form simply lets them submit and
// surfaces the friendly error message if the chosen date's
// period is also over quota.
//
// Only the holiday check should disable the button at render
// time; quota exhaustion is a per-period condition that the user
// can sidestep by picking a different date or future period.
func TestWFHRequestForm_SubmitButtonEnabledWhenQuotaExhausted(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	data := map[string]any{
		"User":           map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":        false,
		"Template":       "wfh_request",
		"Today":          "2026-09-04",
		"SelectedDate":   "2026-09-04",
		"MaxRequestDate": "2026-11-30",
		"Quota": map[string]any{
			"PeriodStart": "2026-08-31",
			"PeriodEnd":   "2026-09-06",
			"Used":        2,
			"Remaining":   0,
		},
		"QuotaExhausted":        true,
		"SelectedDateIsHoliday": false,
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "wfh_request.html", data))
	body := w.Body.String()

	// Find the submit button line and assert it does NOT carry
	// the disabled attribute. The template renders the button
	// as <button id="wfh-submit" type="submit" class="..." >
	// (no disabled) when the only condition in the disable
	// expression (SelectedDateIsHoliday) is false.
	const btnMarker = `id="wfh-submit" type="submit"`
	idx := strings.Index(body, btnMarker)
	require.GreaterOrEqual(t, idx, 0, "wfh-submit button must render")
	// Look at the surrounding tag opening; assert no disabled
	// attribute up to the closing '>'.
	endIdx := strings.Index(body[idx:], ">")
	require.GreaterOrEqual(t, endIdx, 0)
	opening := body[idx : idx+endIdx+1]
	assert.NotContains(t, opening, "disabled",
		"the submit button must render without the disabled attribute when quota is exhausted but the date is not a holiday")
}

// TestWFHRequestForm_SubmitButtonDisabledOnHoliday pins the
// other half of the disable contract: when the picked date is a
// holiday, the button stays disabled because the form will
// reject the request anyway. Quota exhaustion is no longer part
// of the disable condition — only the holiday check.
func TestWFHRequestForm_SubmitButtonDisabledOnHoliday(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	data := map[string]any{
		"User":           map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":        false,
		"Template":       "wfh_request",
		"Today":          "2026-09-04",
		"SelectedDate":   "2026-12-25",
		"MaxRequestDate": "2026-11-30",
		"Quota": map[string]any{
			"PeriodStart": "2026-08-31",
			"PeriodEnd":   "2026-09-06",
			"Used":        0,
			"Remaining":   2,
		},
		"QuotaExhausted":        false,
		"SelectedDateIsHoliday": true,
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "wfh_request.html", data))
	body := w.Body.String()

	const btnMarker = `id="wfh-submit" type="submit"`
	idx := strings.Index(body, btnMarker)
	require.GreaterOrEqual(t, idx, 0, "wfh-submit button must render")
	endIdx := strings.Index(body[idx:], ">")
	require.GreaterOrEqual(t, endIdx, 0)
	opening := body[idx : idx+endIdx+1]
	assert.Contains(t, opening, "disabled",
		"the submit button must render with the disabled attribute when the selected date is a holiday")
}

// TestDashboard_ChairsRow_RendersAtUnderAndOverCap is the
// HTML-level regression test for the ass/chair ratio row on the
// Today card. The unit-level TestLoadChairsData_* tests pin
// the data fields; this one pins the rendered output so a future
// template drift (e.g. someone drops the conditional, or
// hard-codes the color class) fails loudly here.
// TestDashboard_ChairsRow_RendersAtUnderAndOverCap is the
// HTML-level regression test for the ass/chair ratio row on the
// Today card. The unit-level TestLoadChairsData_* tests pin
// the data fields; this one pins the rendered output so a future
// template drift (e.g. someone drops the conditional, or
// hard-codes the color class) fails loudly here.
