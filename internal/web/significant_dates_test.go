package web

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/rota"
	"github.com/inful/madhatter/internal/significantdates"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupSignificantDatesHandler builds a handler with the significant
// dates service wired in, over a fresh migrated database.
func setupSignificantDatesHandler(t *testing.T) (*database.DB, *Handler, *significantdates.Service) {
	t.Helper()
	db, err := database.New(t.TempDir() + "/significant_dates_test.db")
	require.NoError(t, err)
	tmpl, err := parseTemplates()
	require.NoError(t, err)
	service := significantdates.NewService(db, 7)
	h := &Handler{
		db:               db,
		authMiddleware:   &auth.Middleware{},
		tmpl:             tmpl,
		maintenance:      rota.NewScheduleMaintenance(db),
		significantDates: service,
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, h, service
}

// withSession injects a fake session row into the request context,
// simulating a logged-in user as the web auth middleware would do.
// The user id is what the admin handlers record as the creator.
func withSession(r *http.Request, email, name, userID string, isAdmin bool) *http.Request {
	admin := int64(0)
	if isAdmin {
		admin = 1
	}
	row := &sqlc.GetSessionByTokenRow{
		UserID:  userID,
		Email:   email,
		Name:    name,
		IsAdmin: sql.NullInt64{Int64: admin, Valid: true},
	}
	ctx := context.WithValue(r.Context(), auth.UserContextKey, row)
	return r.WithContext(ctx)
}

// daysFromNow returns the date n days from today, as YYYY-MM-DD.
func daysFromNow(n int) string {
	return time.Now().UTC().AddDate(0, 0, n).Format("2006-01-02")
}

// TestHandleSignificantDatesPage_ListsEveryItem pins that the admin
// page shows every item — including one whose date has passed, which
// must stay findable and editable.
func TestHandleSignificantDatesPage_ListsEveryItem(t *testing.T) {
	ctx := context.Background()
	_, h, service := setupSignificantDatesHandler(t)

	_, err := service.Create(ctx, significantdates.SignificantDate{
		Title:      "Past deadline",
		Date:       "2020-01-01",
		Recurrence: significantdates.RecurrenceNone,
	}, "")
	require.NoError(t, err)
	_, err = service.Create(ctx, significantdates.SignificantDate{
		Title:      "Future deadline",
		Date:       "2030-01-01",
		Recurrence: significantdates.RecurrenceNone,
	}, "")
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin/dates", nil)
	req = withSession(req, "admin@example.com", "Ada Admin", "", true)
	rr := httptest.NewRecorder()
	h.handleSignificantDatesPage(rr, req)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	assert.Contains(t, body, "Past deadline", "an item whose date has passed must stay findable")
	assert.Contains(t, body, "Future deadline")
}

// TestHandleSignificantDatesCreate_StoresTheItem pins the create
// path and the audit trail: the creator comes from the session, never
// from the form.
func TestHandleSignificantDatesCreate_StoresTheItem(t *testing.T) {
	ctx := context.Background()
	db, h, _ := setupSignificantDatesHandler(t)

	_, err := db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "admin-1",
		Email:      "admin@example.com",
		Name:       "Ada Admin",
		Provider:   "test",
		ProviderID: "admin-1",
		IsAdmin:    sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)

	body := "title=Leave+deadline&description=Ask+early&date=2026-12-20&recurrence=yearly&lead_days=14&created_by=someone-else"
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/admin/dates", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withSession(req, "admin@example.com", "Ada Admin", "admin-1", true)
	rr := httptest.NewRecorder()
	h.handleSignificantDatesCreate(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())

	items, err := db.ListSignificantDates(ctx)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "Leave deadline", items[0].Title)
	assert.Equal(t, "Ask early", items[0].Description)
	assert.Equal(t, "2026-12-20", items[0].Date)
	assert.Equal(t, significantdates.RecurrenceYearly, items[0].Recurrence)
	require.NotNil(t, items[0].LeadDays)
	assert.Equal(t, 14, *items[0].LeadDays)
	require.NotNil(t, items[0].CreatedBy)
	assert.Equal(t, "admin-1", *items[0].CreatedBy,
		"the creator comes from the session, never from the form")
}

// TestHandleSignificantDatesUpdate_ChangesTheItem pins the edit path.
func TestHandleSignificantDatesUpdate_ChangesTheItem(t *testing.T) {
	ctx := context.Background()
	db, h, service := setupSignificantDatesHandler(t)

	created, err := service.Create(ctx, significantdates.SignificantDate{
		Title:      "Old title",
		Date:       "2026-12-20",
		Recurrence: significantdates.RecurrenceNone,
	}, "")
	require.NoError(t, err)

	body := "title=New+title&description=New+description&date=2026-12-21&recurrence=none&lead_days="
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/admin/dates/"+created.ID, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withSession(req, "admin@example.com", "Ada Admin", "", true)
	req = testutil.WithURLParam(req, "id", created.ID)
	rr := httptest.NewRecorder()
	h.handleSignificantDatesUpdate(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())

	items, err := db.ListSignificantDates(ctx)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "New title", items[0].Title)
	assert.Equal(t, "New description", items[0].Description)
	assert.Equal(t, "2026-12-21", items[0].Date)
	assert.Nil(t, items[0].LeadDays, "an empty lead_days field means the global default")
}

// TestHandleSignificantDatesDelete_RemovesTheItem pins the delete
// path.
func TestHandleSignificantDatesDelete_RemovesTheItem(t *testing.T) {
	ctx := context.Background()
	db, h, service := setupSignificantDatesHandler(t)

	created, err := service.Create(ctx, significantdates.SignificantDate{
		Title:      "Doomed",
		Date:       "2026-12-20",
		Recurrence: significantdates.RecurrenceNone,
	}, "")
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/admin/dates/"+created.ID+"/delete", nil)
	req = withSession(req, "admin@example.com", "Ada Admin", "", true)
	req = testutil.WithURLParam(req, "id", created.ID)
	rr := httptest.NewRecorder()
	h.handleSignificantDatesDelete(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())

	items, err := db.ListSignificantDates(ctx)
	require.NoError(t, err)
	assert.Empty(t, items)
}

// TestHandleSignificantDatesCreate_RejectsBadValues pins that the
// handler validates its own input: a bad value is a 400 and nothing
// is written. The database's CHECK constraints are the last line, not
// the first.
func TestHandleSignificantDatesCreate_RejectsBadValues(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"empty title", "title=&date=2026-12-20&recurrence=none"},
		{"malformed date", "title=Deadline&date=not-a-date&recurrence=none"},
		{"unknown recurrence", "title=Deadline&date=2026-12-20&recurrence=weekly"},
		{"negative lead days", "title=Deadline&date=2026-12-20&recurrence=none&lead_days=-3"},
		{"non-numeric lead days", "title=Deadline&date=2026-12-20&recurrence=none&lead_days=soon"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db, h, _ := setupSignificantDatesHandler(t)

			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/admin/dates", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req = withSession(req, "admin@example.com", "Ada Admin", "", true)
			rr := httptest.NewRecorder()
			h.handleSignificantDatesCreate(rr, req)

			assert.Equal(t, http.StatusBadRequest, rr.Code, "body=%s", rr.Body.String())

			items, err := db.ListSignificantDates(ctx)
			require.NoError(t, err)
			assert.Empty(t, items, "a refused value must not write a row")
		})
	}
}

// TestHandleSignificantDates_RawHTTPRejectsMissingSession is the
// defense-in-depth safety net: with no session in the context the
// handler must refuse with a 401 before it reads the form body, and
// no row may be written.
//
// The handler is called directly — through the router a session-less
// POST is a redirect to /login and the CSRF middleware answers 403.
func TestHandleSignificantDates_RawHTTPRejectsMissingSession(t *testing.T) {
	ctx := context.Background()
	db, h, _ := setupSignificantDatesHandler(t)

	body := "title=Injected&date=2026-12-20&recurrence=none"
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/admin/dates", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.handleSignificantDatesCreate(rr, req)

	assert.Equal(t, http.StatusUnauthorized, rr.Code, "body=%s", rr.Body.String())

	items, err := db.ListSignificantDates(ctx)
	require.NoError(t, err)
	assert.Empty(t, items, "no session must mean no row")
}

// TestHandleSignificantDates_RawHTTPRejectsNonAdmin is the other half
// of the safety net: a signed-in non-admin gets a 403 and no row.
func TestHandleSignificantDates_RawHTTPRejectsNonAdmin(t *testing.T) {
	ctx := context.Background()
	db, h, _ := setupSignificantDatesHandler(t)

	body := "title=Injected&date=2026-12-20&recurrence=none"
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/admin/dates", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withSession(req, "alice@example.com", "Alice", "", false)
	rr := httptest.NewRecorder()
	h.handleSignificantDatesCreate(rr, req)

	assert.Equal(t, http.StatusForbidden, rr.Code, "body=%s", rr.Body.String())

	items, err := db.ListSignificantDates(ctx)
	require.NoError(t, err)
	assert.Empty(t, items, "a non-admin must not write a row")
}

// TestSignificantDates_RenderedOnThePages pins the surfaces: the
// dashboard, the leave-proposal form (both render paths) and the
// leave requests list all show the dates that are due soon, and none
// of them shows a date that is not.
func TestSignificantDates_RenderedOnThePages(t *testing.T) {
	ctx := context.Background()
	db, h, service := setupSignificantDatesHandler(t)

	_, err := service.Create(ctx, significantdates.SignificantDate{
		Title:      "Due soon",
		Date:       daysFromNow(3),
		Recurrence: significantdates.RecurrenceNone,
	}, "")
	require.NoError(t, err)
	_, err = service.Create(ctx, significantdates.SignificantDate{
		Title:      "Not due yet",
		Date:       daysFromNow(60),
		Recurrence: significantdates.RecurrenceNone,
	}, "")
	require.NoError(t, err)

	_, err = db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// The dashboard.
	dashboard := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	dashboard = withSession(dashboard, "alice@example.com", "Alice", "", false)
	dashboardRec := httptest.NewRecorder()
	h.handleDashboard(dashboardRec, dashboard)
	require.Equal(t, http.StatusOK, dashboardRec.Code, "body=%s", dashboardRec.Body.String())
	assert.Contains(t, dashboardRec.Body.String(), "Due soon")
	assert.NotContains(t, dashboardRec.Body.String(), "Not due yet")

	// The leave-proposal form (the GET).
	form := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/report", nil)
	form = withSession(form, "alice@example.com", "Alice", "", false)
	formRec := httptest.NewRecorder()
	h.handleLeaveReport(formRec, form)
	require.Equal(t, http.StatusOK, formRec.Code, "body=%s", formRec.Body.String())
	assert.Contains(t, formRec.Body.String(), "Due soon")
	assert.NotContains(t, formRec.Body.String(), "Not due yet")

	// The leave-proposal form again, on the POST-error re-render: a
	// path that is easy to miss, and the block would be silently
	// absent there.
	badForm := httptest.NewRequestWithContext(ctx, http.MethodPost, "/leave/report",
		strings.NewReader("member_id=x&start_date=nonsense&end_date=nonsense"))
	badForm.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badForm = withSession(badForm, "alice@example.com", "Alice", "", false)
	badFormRec := httptest.NewRecorder()
	h.handleLeaveReport(badFormRec, badForm)
	require.Equal(t, http.StatusBadRequest, badFormRec.Code, "body=%s", badFormRec.Body.String())
	assert.Contains(t, badFormRec.Body.String(), "Due soon")
	assert.NotContains(t, badFormRec.Body.String(), "Not due yet")

	// The leave requests list.
	requests := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests", nil)
	requests = withSession(requests, "alice@example.com", "Alice", "", false)
	requestsRec := httptest.NewRecorder()
	h.handleLeaveRequests(requestsRec, requests)
	require.Equal(t, http.StatusOK, requestsRec.Code, "body=%s", requestsRec.Body.String())
	assert.Contains(t, requestsRec.Body.String(), "Due soon")
	assert.NotContains(t, requestsRec.Body.String(), "Not due yet")
}
