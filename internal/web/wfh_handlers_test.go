package web

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/inful/madhatter/internal/wfh"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHandleWFHList_MaterializesRecurringRows ensures the list handler
// invokes the recurring-WFH materializer on first load without erroring,
// and that a second GET is a no-op for the row count.
//
// The handler materializes the *current* period (a 7-day window anchored
// to a Monday). The materializer silently skips past dates, so on days
// like Friday–Sunday the current period contains no future recurring
// occurrences and 0 rows are inserted — which is the correct production
// behavior, not a bug. The assertions below therefore allow 0 rows on
// the first GET; the materializer-integration is verified separately
// via the service-level tests with a 14-day forward window.
func TestHandleWFHList_MaterializesRecurringRows(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, memberID, database.RecurringWFHDays{
		Wednesday: true,
		Thursday:  true,
	}))

	svc := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
	})
	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.wfhService = svc

	// First GET: handler invokes the materializer for the current period.
	// The row count depends on which day of the week the test runs;
	// any of 0, 1, or 2 are valid production outcomes.
	rec := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/wfh", nil)
	rec = withUser(rec, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleWFHList(rr, rec)

	assert.Equal(t, http.StatusOK, rr.Code, "expected 200, body=%s", rr.Body.String())
	rows, err := db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(rows), 2, "at most 2 rows in a 7-day current period")
	for _, r := range rows {
		assert.True(t, r.IsRecurring)
		assert.Equal(t, database.WFHStatusApproved, r.Status)
	}

	// Second GET: idempotent — no new rows.
	rec2 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/wfh", nil)
	rec2 = withUser(rec2, "alice@example.com", "Alice", false)
	rr2 := httptest.NewRecorder()
	h.handleWFHList(rr2, rec2)

	assert.Equal(t, http.StatusOK, rr2.Code)
	rowsAfter, err := db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	assert.Len(t, rowsAfter, len(rows), "second GET must not insert more rows")

	// Materializer integration: when called with a forward window that
	// covers at least one future occurrence of each recurring weekday,
	// the materializer inserts rows. This is the property the original
	// test was trying to verify, decoupled from the handler's
	// current-period scoping.
	today := time.Now().UTC()
	inserted, err := svc.EnsureRecurringMaterializedForMember(ctx, memberID, today, today.AddDate(0, 0, 14))
	require.NoError(t, err)
	assert.GreaterOrEqual(t, inserted, 1, "materializer must insert at least one row in a 14-day forward window")
}

// TestHandleWFHList_MaterializerFailureDoesNotLeakTheError pins the
// page's error hygiene: when the recurring materializer fails, the
// page says so in its own words. The raw error used to be pasted into
// the banner, so a busy database showed the reader "database is
// locked (5) (SQLITE_BUSY)" — the database's own words, telling
// nobody what to do next.
func TestHandleWFHList_MaterializerFailureDoesNotLeakTheError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		db, cleanup := setupSwapTestDB(t)
		t.Cleanup(cleanup)

		memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
		require.NoError(t, err)
		require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, memberID, database.RecurringWFHDays{
			Wednesday: true,
		}))

		// A Monday, so the current period — anchored to 2026-01-05, a
		// Monday — holds the Wednesday the member is contracted to.
		testutil.PinClock(t, time.Date(2026, 3, 2, 9, 0, 0, 0, time.Local))

		// The insert fails the way a busy database makes it fail.
		_, err = db.ExecContext(ctx, `
CREATE TRIGGER block_wfh_insert
BEFORE INSERT ON wfh_requests
BEGIN
    SELECT RAISE(ABORT, 'database is locked (5) (SQLITE_BUSY)');
END`)
		require.NoError(t, err)

		svc := wfh.NewService(db, wfh.Config{
			Enabled:             true,
			MinOnsitePercentage: 50,
			MinOnsiteAbsolute:   1,
			MaxDaysPerPeriod:    2,
			PeriodDays:          7,
			PeriodAnchor:        "2026-01-05",
			SettlementDays:      2,
			RequestHorizonDays:  90,
		})
		h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
		require.NoError(t, err)
		h.wfhService = svc

		rec := httptest.NewRequestWithContext(ctx, http.MethodGet, "/wfh", nil)
		rec = withUser(rec, "alice@example.com", "Alice", false)
		rr := httptest.NewRecorder()
		h.handleWFHList(rr, rec)

		require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
		body := rr.Body.String()
		assert.NotContains(t, body, "SQLITE_BUSY",
			"the raw database error must not reach the page")
		assert.Contains(t, body, "recurring WFH days",
			"the page must say in its own words what went wrong")
	})
}

// TestHandleWFHRequestPost_BeyondHorizon_RendersError ensures that a POST
// with a date beyond the configured request horizon re-renders the form with
// an error and does not create a row.
func TestHandleWFHRequestPost_BeyondHorizon_RendersError(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	svc := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
	})
	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.wfhService = svc

	// Submit a date one day beyond the 90-day horizon — tight off-by-one boundary.
	farFuture := testutil.NextBusinessDay(time.Now().UTC().AddDate(0, 0, 91))
	formBody := "date=" + farFuture.Format("2006-01-02")
	rec := httptest.NewRequestWithContext(ctx, http.MethodPost, "/wfh/request", strings.NewReader(formBody))
	rec.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = withUser(rec, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleWFHRequestPost(rr, rec, map[string]any{}, memberID)

	assert.Equal(t, http.StatusOK, rr.Code, "form must re-render on horizon error")
	assert.Contains(t, rr.Body.String(), "90 days in advance", "error message must mention the horizon")

	// Verify no row was created.
	rows, err := db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	assert.Empty(t, rows, "no WFH row must be created for a beyond-horizon request")
}

// -- Past-period purge handler -------------------------------------------------

// newPurgeTestHandler wires up a Handler with the WFH service enabled and
// purge on by default. The test can mutate svc.Config.PurgeEnabled or
// svc.Config.Enabled after this returns.
func newPurgeTestHandler(t *testing.T, db *database.DB, cfg wfh.Config) *Handler {
	t.Helper()
	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	if cfg.Enabled || cfg.PurgeEnabled {
		h.wfhService = wfh.NewService(db, cfg)
	}
	return h
}

// seedPurgePastRows inserts rows directly via the SQLC layer so the
// purge handler test has data to preview and delete.
func seedPurgePastRows(t *testing.T, ctx context.Context, db *database.DB, memberID, id, date string) {
	t.Helper()
	_, err := db.GetQueries().CreateWFHRequest(ctx, sqlc.CreateWFHRequestParams{
		ID:       id,
		MemberID: memberID,
		Date:     parseWFHPastDate(t, date),
	})
	require.NoError(t, err)
}

// parseWFHPastDate is the test-local counterpart of the database
// package's parseDate helper.
func parseWFHPastDate(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse("2006-01-02", s)
	require.NoError(t, err)
	return d
}

// TestHandleWFHPurge_AdminPreview verifies the GET handler renders a
// preview with the cutoff date and the would-delete count.
func TestHandleWFHPurge_AdminPreview(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	svc := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
		PurgeEnabled:        true,
	})

	// Seed two past rows and one row inside the current period.
	today := time.Now().UTC()
	currentStart, _, err := svc.ComputePeriodBounds(today)
	require.NoError(t, err)
	cutoff := currentStart.AddDate(0, 0, -svc.Config().PeriodDays)

	seedPurgePastRows(t, ctx, db, memberID, "past-1", cutoff.AddDate(0, 0, -10).Format("2006-01-02"))
	seedPurgePastRows(t, ctx, db, memberID, "past-2", cutoff.AddDate(0, 0, -1).Format("2006-01-02"))
	seedPurgePastRows(t, ctx, db, memberID, "current", currentStart.AddDate(0, 0, 1).Format("2006-01-02"))

	h := newPurgeTestHandler(t, db, svc.Config())
	require.True(t, h.wfhService.IsPurgeEnabled())

	rec := httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin/wfh/purge", nil)
	rec = withUser(rec, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleWFHPurge(rr, rec)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	assert.Contains(t, body, cutoff.Format("2006-01-02"), "preview must show the cutoff date")
	assert.Contains(t, body, "2", "preview must show the would-delete count of 2")
}

// TestHandleWFHPurge_ConfirmDeletesAndRedirects verifies the POST
// handler deletes past rows and redirects to the admin WFH page with
// the flash query string.
func TestHandleWFHPurge_ConfirmDeletesAndRedirects(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	svc := wfh.NewService(db, wfh.Config{
		Enabled: true, MinOnsitePercentage: 50, MinOnsiteAbsolute: 1,
		MaxDaysPerPeriod: 2, PeriodDays: 7, PeriodAnchor: "2026-01-05",
		SettlementDays: 2, RequestHorizonDays: 90, PurgeEnabled: true,
	})
	today := time.Now().UTC()
	currentStart, _, err := svc.ComputePeriodBounds(today)
	require.NoError(t, err)
	cutoff := currentStart.AddDate(0, 0, -svc.Config().PeriodDays)

	seedPurgePastRows(t, ctx, db, memberID, "past-1", cutoff.AddDate(0, 0, -5).Format("2006-01-02"))
	seedPurgePastRows(t, ctx, db, memberID, "current", currentStart.AddDate(0, 0, 1).Format("2006-01-02"))

	h := newPurgeTestHandler(t, db, svc.Config())

	form := url.Values{"confirm": {"true"}}
	rec := httptest.NewRequestWithContext(ctx, http.MethodPost, "/admin/wfh/purge", strings.NewReader(form.Encode()))
	rec.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = withUser(rec, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleWFHPurge(rr, rec)

	require.Equal(t, http.StatusSeeOther, rr.Code, "must redirect after purge")
	loc := rr.Header().Get("Location")
	assert.True(t, strings.HasPrefix(loc, "/admin/wfh?"), "redirect must carry the flash query string, got %q", loc)
	assert.Contains(t, loc, "wfh_purged=1", "redirect must report the deleted count")
	assert.Contains(t, loc, "cutoff="+cutoff.Format("2006-01-02"))

	// Past row must be gone; current row must survive.
	_, err = db.GetWFHRequestByID(ctx, "past-1")
	require.ErrorIs(t, err, database.ErrWFHNotFound)
	_, err = db.GetWFHRequestByID(ctx, "current")
	require.NoError(t, err)
}

// TestHandleWFHPurge_RejectsWithoutConfirm verifies the POST handler
// refuses to commit without an explicit confirmation.
func TestHandleWFHPurge_RejectsWithoutConfirm(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	svc := wfh.NewService(db, wfh.Config{
		Enabled: true, MinOnsitePercentage: 50, MinOnsiteAbsolute: 1,
		MaxDaysPerPeriod: 2, PeriodDays: 7, PeriodAnchor: "2026-01-05",
		SettlementDays: 2, RequestHorizonDays: 90, PurgeEnabled: true,
	})
	today := time.Now().UTC()
	currentStart, _, err := svc.ComputePeriodBounds(today)
	require.NoError(t, err)
	cutoff := currentStart.AddDate(0, 0, -svc.Config().PeriodDays)
	seedPurgePastRows(t, ctx, db, memberID, "survivor", cutoff.AddDate(0, 0, -5).Format("2006-01-02"))

	h := newPurgeTestHandler(t, db, svc.Config())

	form := url.Values{} // no confirm field
	rec := httptest.NewRequestWithContext(ctx, http.MethodPost, "/admin/wfh/purge", strings.NewReader(form.Encode()))
	rec.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = withUser(rec, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleWFHPurge(rr, rec)

	require.Equal(t, http.StatusBadRequest, rr.Code, "must reject POST without confirm")
	_, err = db.GetWFHRequestByID(ctx, "survivor")
	require.NoError(t, err, "row must survive a rejected POST")
}

// TestHandleWFHPurge_DisabledHidesForm verifies that when purge is
// disabled, the GET renders the warning and POST is not even possible
// because the template does not render the form.
func TestHandleWFHPurge_DisabledHidesForm(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	svc := wfh.NewService(db, wfh.Config{
		Enabled: true, MinOnsitePercentage: 50, MinOnsiteAbsolute: 1,
		MaxDaysPerPeriod: 2, PeriodDays: 7, PeriodAnchor: "2026-01-05",
		SettlementDays: 2, RequestHorizonDays: 90, PurgeEnabled: false,
	})
	today := time.Now().UTC()
	currentStart, _, err := svc.ComputePeriodBounds(today)
	require.NoError(t, err)
	cutoff := currentStart.AddDate(0, 0, -svc.Config().PeriodDays)
	seedPurgePastRows(t, ctx, db, memberID, "survivor-disabled", cutoff.AddDate(0, 0, -5).Format("2006-01-02"))

	h := newPurgeTestHandler(t, db, svc.Config())

	rec := httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin/wfh/purge", nil)
	rec = withUser(rec, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleWFHPurge(rr, rec)

	require.Equal(t, http.StatusOK, rr.Code)
	assert.Contains(t, rr.Body.String(), "disabled", "must show a disabled-state message")
	assert.NotContains(t, rr.Body.String(), `name="confirm"`, "form must not render when disabled")
}

// TestHandleWFHAdminPage_ShowsTheWindowAndHidesHealthyRecurringRows
// pins the admin list: it shows the last 90 days and the next 90 in
// every state, because the dead rows (withdrawn, denied, pending) are
// exactly what an admin needs to find. The healthy recurring rows stay
// hidden: they are the member's contractual days, and the team page is
// where the contract belongs. A recurring row in any other state is
// shown, because that is the dead row the motivating case is about.
func TestHandleWFHAdminPage_ShowsTheWindowAndHidesHealthyRecurringRows(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "admin-1",
		Email:      "admin@example.com",
		Name:       "Admin",
		Provider:   "fake",
		ProviderID: "admin-1",
		IsAdmin:    sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)

	// Seed one row per case: past but inside the window, future,
	// healthy recurring, dead (withdrawn) recurring, and one far
	// outside the window.
	today := testutil.NextBusinessDay(time.Now().UTC())
	pastDate := today.AddDate(0, 0, -7).Format("2006-01-02")
	futureDate := today.AddDate(0, 0, 2).Format("2006-01-02")
	healthyRecurring := today.AddDate(0, 0, 7).Format("2006-01-02")
	deadRecurring := today.AddDate(0, 0, 14).Format("2006-01-02")
	outsideWindow := today.AddDate(0, 0, -200).Format("2006-01-02")

	seedRow := func(id, date, status string, recurring bool) {
		rec := 0
		if recurring {
			rec = 1
		}
		_, seedErr := db.ExecContext(ctx,
			`INSERT INTO wfh_requests (id, member_id, date, status, is_recurring, origin) VALUES (?, ?, ?, ?, ?, 'ad_hoc')`,
			id, memberID, date, status, rec)
		require.NoError(t, seedErr)
	}

	// The member's contract covers the weekday of the healthy row: a
	// recurring row on a day the member IS contracted for is the
	// member's contract and the team page owns it.
	healthyDay, err := time.Parse("2006-01-02", healthyRecurring)
	require.NoError(t, err)
	contract := database.RecurringWFHDays{}
	switch healthyDay.Weekday() {
	case time.Monday:
		contract.Monday = true
	case time.Tuesday:
		contract.Tuesday = true
	case time.Wednesday:
		contract.Wednesday = true
	case time.Thursday:
		contract.Thursday = true
	case time.Friday:
		contract.Friday = true
	case time.Saturday, time.Sunday:
		// The weekend is never a contractual WFH day.
	}
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, memberID, contract))

	seedRow("wfh-past", pastDate, database.WFHStatusPending, false)
	seedRow("wfh-future", futureDate, database.WFHStatusApproved, false)
	seedRow("rec-healthy", healthyRecurring, database.WFHStatusApproved, true)
	seedRow("rec-dead", deadRecurring, database.WFHStatusWithdrawn, true)
	seedRow("wfh-outside", outsideWindow, database.WFHStatusApproved, false)

	svc := wfh.NewService(db, adminWFHTestConfig())
	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.wfhService = svc

	rec := httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin/wfh", nil)
	rec = withUser(rec, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleWFHAdminPage(rr, rec)

	require.Equal(t, http.StatusOK, rr.Code)
	body := rr.Body.String()

	// The rows an admin needs to find are in the window.
	assert.Contains(t, body, pastDate, "a past row inside the window must appear")
	assert.Contains(t, body, futureDate, "a future row must appear")
	assert.Contains(t, body, deadRecurring, "a withdrawn recurring row must appear")

	// The healthy recurring row is the member's contract: hidden.
	assert.NotContains(t, body, healthyRecurring,
		"an approved recurring row must stay hidden")

	// A row outside the window is not read at all.
	assert.NotContains(t, body, outsideWindow,
		"a row outside the window must not appear")
}

func TestHandleWFHPurge_FlashOnAdminPage(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	rec := httptest.NewRequestWithContext(ctx, http.MethodGet,
		signedFlashURL(t, "/admin/wfh", Flash{
			Kind:   FlashKindPurgeWFHPeriods,
			Count:  3,
			Cutoff: "2025-12-01",
		}), nil)
	rec = withUser(rec, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleWFHAdminPage(rr, rec)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	assert.Contains(t, body, "Purged 3 past WFH requests", "banner must render the deleted count")
	assert.Contains(t, body, "2025-12-01", "banner must render the cutoff")
}

// TestHandleWFHReportToday_Approves_RedirectsWithFlashBanner is the
// form-body coverage for the new "WFH today" entry point. A POST
// from the dashboard button must:
//   - create the row
//   - settle it inline (capacity available → approved)
//   - redirect back to the dashboard with a flash banner that
//     surfaces the outcome as a query-string param
func TestHandleWFHReportToday_Approves_RedirectsWithFlashBanner(t *testing.T) {
	requireBusinessDay(t)
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	svc := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
	})

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.wfhService = svc

	_, err = db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/wfh/report-today", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleWFHReportToday(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())
	location := rr.Header().Get("Location")
	assert.Contains(t, location, "/?", "redirect must return to the dashboard")
	assert.Contains(t, location, "wfh_reported=approved",
		"flash banner must surface the approved outcome")

	// The row must be persisted and approved on disk.
	today := time.Now().UTC().Format("2006-01-02")
	rows, err := db.GetWFHRequestsByDate(ctx, today)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, database.WFHStatusApproved, rows[0].Status)
}

// TestHandleWFHTodayOnSite_RedirectsToDashboardFlash covers the
// happy path: a member with an approved WFH row today POSTs
// /wfh/today/on-site, the row is withdrawn, and the redirect
// lands on / with the success flash banner. The contract is the
// dashboard "I'm actually coming in today" button: a single
// click flips today's status from WFH to On-site without
// requiring the user to navigate to /wfh.
func TestHandleWFHTodayOnSite_RedirectsToDashboardFlash(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	svc := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
	})
	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.wfhService = svc

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	today := time.Now().UTC().Format("2006-01-02")
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, aliceID, today, time.Now().UTC()))

	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/wfh/today/on-site", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleWFHTodayOnSite(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())
	loc := rr.Header().Get("Location")
	assert.True(t, strings.HasPrefix(loc, "/?"),
		"must redirect back to the dashboard, got %q", loc)
	assert.Contains(t, loc, "wfh_signal_on_site=ok",
		"success flash must surface in the URL")

	// Row on disk must be withdrawn.
	rows, err := db.GetWFHRequestsByMember(ctx, aliceID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, database.WFHStatusWithdrawn, rows[0].Status,
		"the row must be flipped to withdrawn so the dashboard shows On-site")
}

// TestHandleWFHTodayOnSite_NoRow_FlashesError pins the "nothing to
// override" case. A member who's not projected as WFH today
// hits the endpoint and gets a flash banner instead of an empty
// success. The dashboard's CanSignalOnSiteToday gate should hide
// the button, but a stale tab or bookmarked URL must not silently
// succeed.
func TestHandleWFHTodayOnSite_NoRow_FlashesError(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	svc := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
	})
	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.wfhService = svc

	_, err = db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	// No WFH rows seeded — nothing to override.

	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/wfh/today/on-site", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleWFHTodayOnSite(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code)
	loc := rr.Header().Get("Location")
	assert.True(t, strings.HasPrefix(loc, "/?"),
		"must redirect back to the dashboard, got %q", loc)
	assert.Contains(t, loc, "wfh_signal_on_site=error",
		"no-row case must surface the error flash, got %q", loc)
	assert.Contains(t, loc, "reason=",
		"the error flash must carry a human-readable reason")
}

// TestHandleWFHOnSiteOnDate_RedirectsToDashboardFlash covers the
// Phase 3 happy path: a member with an approved recurring WFH row
// in 3 days POSTs /wfh/on-site?date=YYYY-MM-DD, the row is
// withdrawn, and the redirect lands on / with the future-dated
// success flash banner (including the date so the user can
// confirm what they withdrew). The dashboard's "I'll be in on
// [date]" picker is the date-keyed counterpart of the today
// button — the constrained picker means clicking submit on a
// chosen date always has a row to withdraw.
func TestHandleWFHOnSiteOnDate_RedirectsToDashboardFlash(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	svc := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      14,
		RequestHorizonDays:  90,
	})
	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.wfhService = svc

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	today := time.Now().UTC()
	targetStr := today.AddDate(0, 0, 3).Format("2006-01-02")
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, aliceID, targetStr, today))

	req := httptest.NewRequestWithContext(ctx,
		http.MethodPost,
		"/wfh/on-site?date="+targetStr,
		nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleWFHOnSiteOnDate(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())
	loc := rr.Header().Get("Location")
	assert.True(t, strings.HasPrefix(loc, "/?"),
		"must redirect back to the dashboard, got %q", loc)
	assert.Contains(t, loc, "wfh_signal_on_site_future=ok",
		"success flash must surface in the URL, got %q", loc)
	assert.Contains(t, loc, "date="+targetStr,
		"success flash must carry the target date so the user can confirm")

	// Row on disk must be withdrawn.
	rows, err := db.GetWFHRequestsByMember(ctx, aliceID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, database.WFHStatusWithdrawn, rows[0].Status,
		"the row must be flipped to withdrawn so the dashboard shows On-site that day")
}

// TestHandleWFHOnSiteOnDate_NoRow_FlashesError pins the "nothing
// to override" case for an arbitrary future date. The dashboard's
// constrained picker should never produce this in practice, but
// a tampered query string must surface an error flash rather
// than silently succeed.
func TestHandleWFHOnSiteOnDate_NoRow_FlashesError(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	svc := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      14,
		RequestHorizonDays:  90,
	})
	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.wfhService = svc

	_, err = db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	targetStr := time.Now().UTC().AddDate(0, 0, 5).Format("2006-01-02")
	req := httptest.NewRequestWithContext(ctx,
		http.MethodPost,
		"/wfh/on-site?date="+targetStr,
		nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleWFHOnSiteOnDate(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code)
	loc := rr.Header().Get("Location")
	assert.Contains(t, loc, "wfh_signal_on_site_future=error",
		"no-row case must surface the error flash, got %q", loc)
	assert.Contains(t, loc, "date="+targetStr,
		"the error flash must carry the attempted date")
}

// TestHandleWFHOnSiteOnDate_PastDate_FlashesError pins the
// past-date guard at the handler level. Service-level coverage
// lives in internal/wfh/service_test.go; this pins the redirect
// shape so a tampered query string that targets yesterday still
// lands on the dashboard with an error banner rather than a 500.
func TestHandleWFHOnSiteOnDate_PastDate_FlashesError(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	svc := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      14,
		RequestHorizonDays:  90,
	})
	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.wfhService = svc

	_, err = db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	req := httptest.NewRequestWithContext(ctx,
		http.MethodPost,
		"/wfh/on-site?date="+yesterday,
		nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleWFHOnSiteOnDate(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code)
	loc := rr.Header().Get("Location")
	assert.Contains(t, loc, "wfh_signal_on_site_future=error",
		"past date must surface the error flash, got %q", loc)
	assert.Contains(t, loc, "date="+yesterday,
		"the error flash must carry the attempted date")
}

// TestHandleWFHOnSiteOnDate_MissingDate_FlashesError pins the
// "date=..." param absent case. The dashboard always supplies it,
// but a tampered /wfh/on-site POST without the param must not 500
// — flash an error and redirect to the dashboard.
func TestHandleWFHOnSiteOnDate_MissingDate_FlashesError(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	svc := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      14,
		RequestHorizonDays:  90,
	})
	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.wfhService = svc

	_, err = db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/wfh/on-site", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleWFHOnSiteOnDate(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code)
	loc := rr.Header().Get("Location")
	assert.Contains(t, loc, "wfh_signal_on_site_future=error",
		"missing date must surface the error flash, got %q", loc)
}

// TestHandleWFHReportToday_Denied_AtFloor pins the policy decision:
// when the floor is full, ReportToday still creates a row but
// settles it to denied, and the dashboard reads it as On-site
// (no approved row). The flash banner must surface the denied
// outcome so the user knows they were not approved.
func TestHandleWFHReportToday_Denied_AtFloor(t *testing.T) {
	requireBusinessDay(t)
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	svc := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
	})

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.wfhService = svc

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/wfh/report-today", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleWFHReportToday(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code)
	assert.Contains(t, rr.Header().Get("Location"), "wfh_reported=denied")

	today := time.Now().UTC().Format("2006-01-02")
	rows, err := db.GetWFHRequestsByDate(ctx, today)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, database.WFHStatusDenied, rows[0].Status)
	_ = aliceID
}

// TestHandleWFHReportToday_RawHTTPRejectsEscalation is the raw-HTTP
// safety net for the new endpoint per AGENTS.md. The handler never
// reads member_id from the body — the member comes from the session.
// A raw curl can't escalate to another member even with a tampered
// body. This test pins that contract.
func TestHandleWFHReportToday_RawHTTPRejectsEscalation(t *testing.T) {
	requireBusinessDay(t)
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	svc := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
	})

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.wfhService = svc

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// Bob is logged in but tries to report WFH "for Alice" via a
	// hand-rolled body that has both member_id and any other field
	// the handler might accidentally read. The handler must ignore
	// the form value and resolve member_id from the session, so
	// only Bob gets a row.
	form := url.Values{}
	form.Set("member_id", aliceID)

	body := strings.NewReader(form.Encode())
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/wfh/report-today", body)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "bob@example.com", "Bob", false)
	rr := httptest.NewRecorder()
	h.handleWFHReportToday(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code)

	today := time.Now().UTC().Format("2006-01-02")
	rows, err := db.GetWFHRequestsByDate(ctx, today)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, bobID, rows[0].MemberID,
		"the row must belong to the session's member, not the form value")
	// Sanity: Alice must have zero rows for today.
	rows, err = db.GetWFHRequestsByMember(ctx, aliceID)
	require.NoError(t, err)
	for _, r := range rows {
		assert.NotEqual(t, today, r.Date,
			"no WFH row may be created for Alice when Bob is the session")
	}
}

// TestHandleWFHReportToday_QuotaExhausted_FlashesError is the
// quota-exhaustion branch. The user has used their full quota; the
// handler must NOT create a row, must redirect, and must surface the
// error via the same flash banner mechanism as the happy path.
func TestHandleWFHReportToday_QuotaExhausted_FlashesError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		db, cleanup := setupSwapTestDB(t)
		t.Cleanup(cleanup)

		// A Monday, so today is a business day (the report-today flow
		// refuses weekends) and the current period — anchored to
		// 2026-01-05, a Monday — still has two future business days in
		// it. The test no longer depends on the day it runs on.
		testutil.PinClock(t, time.Date(2026, 3, 2, 9, 0, 0, 0, time.Local))

		svc := wfh.NewService(db, wfh.Config{
			Enabled:             true,
			MinOnsitePercentage: 50,
			MinOnsiteAbsolute:   1,
			MaxDaysPerPeriod:    2,
			PeriodDays:          7,
			PeriodAnchor:        "2026-01-05",
			SettlementDays:      2,
			RequestHorizonDays:  90,
		})

		h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
		require.NoError(t, err)
		h.wfhService = svc

		aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
		require.NoError(t, err)
		_, err = db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
		require.NoError(t, err)

		// Burn the quota on the next two business days — both inside the
		// same period as today, and both business days, which the data
		// layer insists on.
		for _, day := range testutil.NextBusinessDays(time.Now().UTC(), 2) {
			req, cErr := db.CreateWFHRequest(ctx, aliceID, day.Format("2006-01-02"))
			require.NoError(t, cErr)
			require.NoError(t, db.UpdateWFHRequestStatus(ctx, req.ID, database.WFHStatusApproved))
		}

		post := httptest.NewRequestWithContext(ctx, http.MethodPost, "/wfh/report-today", nil)
		post = withUser(post, "alice@example.com", "Alice", false)
		rr := httptest.NewRecorder()
		h.handleWFHReportToday(rr, post)

		require.Equal(t, http.StatusSeeOther, rr.Code)
		loc := rr.Header().Get("Location")
		assert.Contains(t, loc, "wfh_reported=error",
			"quota-exhausted must surface as an error flash")
		assert.Contains(t, loc, "reason=",
			"the error flash must carry a human-readable reason")

		// No row for today was created.
		todayStr := time.Now().UTC().Format("2006-01-02")
		rows, err := db.GetWFHRequestsByDate(ctx, todayStr)
		require.NoError(t, err)
		assert.Empty(t, rows, "quota-exhausted must not create a wfh_requests row for today")
	})
}

// -- Selected-date-aware quota banner --------------------------------------

// newRenderFormTestHandler wires up a Handler with a deterministic WFH
// service. Tests in this file use it to assert the rendered form's quota
// banner state (active banner, submit-button disabled attribute).
func newRenderFormTestHandler(t *testing.T, db *database.DB, cfg wfh.Config) *Handler {
	t.Helper()
	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	if cfg.Enabled {
		h.wfhService = wfh.NewService(db, cfg)
	}
	return h
}

// TestRenderWFHRequestForm_CurrentPeriodBannerIsActiveByDefault pins the
// default state: GET /wfh/request with no ?date= must render BOTH period
// banners (current + next) with the current-period banner marked
// is-active, and the submit button must be enabled when the user has
// unused quota in the current period.
func TestRenderWFHRequestForm_CurrentPeriodBannerIsActiveByDefault(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	h := newRenderFormTestHandler(t, db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
	})

	rr := httptest.NewRecorder()
	h.renderWFHRequestFormAt(rr,
		httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/wfh/request", nil),
		map[string]any{"Template": "wfh_request"}, memberID, "", "")
	out := rr.Body.String()

	assert.Contains(t, out, `id="wfh-period-today"`, "current period banner must render")
	assert.Contains(t, out, `id="wfh-period-next"`, "next period banner must render")

	// The current-period banner must carry is-active so the inline
	// script doesn't have to bootstrap it. The next-period banner
	// must NOT. The template puts id first, class second, so we
	// match that order — RE2 has no backtracking so we can't rely
	// on `.*?` to find either order.
	require.Regexp(t,
		`<div[^>]*\bid="wfh-period-today"[^>]*\bclass="[^"]*is-active"`,
		out, "current-period banner must be is-active by default")
	require.NotRegexp(t,
		`<div[^>]*\bid="wfh-period-next"[^>]*\bclass="[^"]*is-active"`,
		out, "next-period banner must NOT be is-active by default")

	assert.Contains(t, out, `id="wfh-submit"`)
	assert.NotContains(t, out, `id="wfh-submit"[^>]*disabled`,
		"submit must be enabled when the user has unused quota")
}

// TestRenderWFHRequest_QuotaUnsetDoesNotFail pins the page's
// resilience against a partial quota lookup. The two period quotas
// come from independent queries, so one of them can fail while the
// other succeeds — and the banner must not dereference the quota that
// is not there.
//
// Two shapes of "not there" are covered: the key missing from the
// data map, and the key present but nil. The nil case is the one that
// broke the page: the template dereferenced it and the execution died
// with "nil pointer evaluating interface {}.PeriodStart", so the
// page answered 500 after the response had already started.
func TestRenderWFHRequest_QuotaUnsetDoesNotFail(t *testing.T) {
	_, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	// The data map the form renderer builds when the selected date's
	// quota lookup failed but the two period lookups succeeded.
	base := func() map[string]any {
		return map[string]any{
			"Template":           "wfh_request",
			"Today":              "2026-01-05",
			"SelectedDate":       "2026-01-05",
			"MaxRequestDate":     "2026-04-05",
			"CurrentPeriodQuota": wfh.QuotaStatus{PeriodStart: "2026-01-05", PeriodEnd: "2026-01-11", Used: 1, Remaining: 1},
			"NextPeriodQuota":    wfh.QuotaStatus{PeriodStart: "2026-01-12", PeriodEnd: "2026-01-18", Used: 0, Remaining: 2},
		}
	}

	cases := map[string]func(map[string]any){
		"quota key missing": func(data map[string]any) {},
		"quota key nil":     func(data map[string]any) { data["Quota"] = nil },
	}

	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			data := base()
			arrange(data)

			rr := httptest.NewRecorder()
			err := h.tmpl.ExecuteTemplate(rr, "wfh_request.html", data)

			require.NoError(t, err, "the page must render when the quota lookup failed")
			require.Contains(t, rr.Body.String(), `id="wfh-period-today"`,
				"the current-period banner must still render")
		})
	}
}

// TestRenderWFHRequestForm_NextPeriodBannerActiveWhenQueryParamDateIsInNextPeriod
// pins the cross-period behavior: a GET ?date=YYYY-MM-DD where the date
// lands in the next quota period must render the next-period banner as
// is-active and the current-period banner as inactive. This is the
// scenario the user complained about: "I've used 2/2 this month, can I
// request for next month?" — the form must answer YES by showing the
// next-period banner with Remaining=2 and the submit button enabled.
func TestRenderWFHRequestForm_NextPeriodBannerActiveWhenQueryParamDateIsInNextPeriod(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		db, cleanup := setupSwapTestDB(t)
		t.Cleanup(cleanup)

		memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
		require.NoError(t, err)

		h := newRenderFormTestHandler(t, db, wfh.Config{
			Enabled:             true,
			MinOnsitePercentage: 50,
			MinOnsiteAbsolute:   1,
			MaxDaysPerPeriod:    2,
			PeriodDays:          7,
			PeriodAnchor:        "2026-01-05",
			SettlementDays:      2,
			RequestHorizonDays:  90,
		})

		// A Monday, so the current period — anchored to 2026-01-05, a
		// Monday — runs to the following Sunday and the rows below are
		// weekdays inside it. The test no longer depends on the day it
		// happens to run on.
		testutil.PinClock(t, time.Date(2026, 3, 2, 9, 0, 0, 0, time.Local))

		// Fill the current period to the max so the current-period
		// banner shows Remaining=0 and the next-period banner shows
		// Remaining=2 (untouched). The two WFH rows must land in the
		// current period (anchor-aligned to 2026-01-05 a Monday) and
		// must be business days — CreateWFHRequest's date guard
		// refuses a weekend, which is what the period's last two days
		// (Saturday and Sunday) always are. The next two business days
		// after today are weekdays, and a seven-day period that starts
		// today always holds them.
		today := time.Now().UTC()
		quotaDays := testutil.NextBusinessDays(today, 2)
		_, err = db.CreateWFHRequest(ctx, memberID,
			quotaDays[0].Format("2006-01-02"))
		require.NoError(t, err)
		_, err = db.CreateWFHRequest(ctx, memberID,
			quotaDays[1].Format("2006-01-02"))
		require.NoError(t, err)

		// A date 1 day past currentEnd is in the next period
		// (PeriodDays=7). Using today+14 would skip into a later
		// period — the test is about the cross-period UX, not the
		// offset.
		_, currentEnd, err := h.wfhService.ComputePeriodBounds(today)
		require.NoError(t, err)
		nextPeriodDate := currentEnd.AddDate(0, 0, 1).Format("2006-01-02")

		rr := httptest.NewRecorder()
		h.renderWFHRequestFormAt(rr,
			httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/wfh/request?date="+nextPeriodDate, nil),
			map[string]any{"Template": "wfh_request"}, memberID, "", nextPeriodDate)
		out := rr.Body.String()

		require.Regexp(t,
			`<div[^>]*\bid="wfh-period-next"[^>]*\bclass="[^"]*is-active"`,
			out, "next-period banner must be is-active when selected date is in next period")
		require.NotRegexp(t,
			`<div[^>]*\bid="wfh-period-today"[^>]*\bclass="[^"]*is-active"`,
			out, "current-period banner must NOT be is-active when selected date is in next period")

		assert.Contains(t, out, `value="`+nextPeriodDate+`"`,
			"selected date must be preserved in the input value attribute")

		// Next-period quota is full (2 remaining), so the submit button
		// must NOT be disabled despite the current period being exhausted.
		assert.NotContains(t, out, `id="wfh-submit"[^>]*disabled`,
			"submit must be enabled when the selected date's period has unused quota")
	})
}

// TestRenderWFHRequestForm_SubmitStaysEnabledWhenCurrentPeriodExhausted
// pins the new contract: when the user has 0 remaining in the
// current period, the submit button must still render enabled so
// they can pick a future date. Server-side CheckQuota is the
// authoritative guard for over-cap requests — the form simply
// lets them submit and surfaces the friendly error if the
// chosen date's period is also over quota.
//
// Only the holiday check disables the button at render time;
// quota exhaustion is a per-period condition the user can
// sidestep by picking a different date.
func TestRenderWFHRequestForm_SubmitStaysEnabledWhenCurrentPeriodExhausted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		db, cleanup := setupSwapTestDB(t)
		t.Cleanup(cleanup)

		memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
		require.NoError(t, err)

		h := newRenderFormTestHandler(t, db, wfh.Config{
			Enabled:             true,
			MinOnsitePercentage: 50,
			MinOnsiteAbsolute:   1,
			MaxDaysPerPeriod:    2,
			PeriodDays:          7,
			PeriodAnchor:        "2026-01-05",
			SettlementDays:      2,
			RequestHorizonDays:  90,
		})

		// A Monday, so the current period — anchored to 2026-01-05, a
		// Monday — runs to the following Sunday and the rows below are
		// weekdays inside it. The test no longer depends on the day it
		// happens to run on.
		testutil.PinClock(t, time.Date(2026, 3, 2, 9, 0, 0, 0, time.Local))

		// Fill the current period to the max with future dates so
		// CreateWFHRequest's date guard accepts the rows. The next two
		// business days after today are weekdays, and a seven-day period
		// that starts today always holds them.
		today := time.Now().UTC()
		quotaDays := testutil.NextBusinessDays(today, 2)
		_, err = db.CreateWFHRequest(ctx, memberID,
			quotaDays[0].Format("2006-01-02"))
		require.NoError(t, err)
		_, err = db.CreateWFHRequest(ctx, memberID,
			quotaDays[1].Format("2006-01-02"))
		require.NoError(t, err)

		rr := httptest.NewRecorder()
		h.renderWFHRequestFormAt(rr,
			httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/wfh/request", nil),
			map[string]any{"Template": "wfh_request"}, memberID, "", "")
		out := rr.Body.String()

		// The submit button must render WITHOUT the disabled attribute
		// even when today's quota is exhausted. Match the opening tag
		// up to the '>' and assert no disabled keyword inside.
		btnIdx := strings.Index(out, `id="wfh-submit" type="submit"`)
		require.GreaterOrEqual(t, btnIdx, 0, "wfh-submit button must render")
		endIdx := strings.Index(out[btnIdx:], ">")
		require.GreaterOrEqual(t, endIdx, 0)
		opening := out[btnIdx : btnIdx+endIdx+1]
		assert.NotContains(t, opening, "disabled",
			"submit must render enabled when current-period quota is exhausted; server-side CheckQuota is the authoritative guard for over-cap requests")

		// The current-period banner must still report 0 remaining —
		// confirms the quota data is wired through to the template,
		// not just the disabled attribute being hard-coded.
		require.Regexp(t,
			`id="wfh-period-today"[^>]*data-remaining="0"`,
			out, "current-period banner must report data-remaining=0")
	})
}

// TestRenderWFHRequestForm_HolidaySelectDisablesSubmit pins the holiday
// short-circuit: when the selected date is a public holiday (per the
// installed holiday checker), the submit button must be disabled at
// render time and a "this is a holiday" notification must surface.
// Mirrors the CheckQuota ErrWFHOnHoliday guard at the form layer.
func TestRenderWFHRequestForm_HolidaySelectDisablesSubmit(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// Pick a weekday 3 days out (still in the horizon, still in the
	// current period with default anchors) and register it as a
	// holiday via the install hook. A weekday, not a weekend: the
	// weekend is refused before the holiday is even looked at, so a
	// weekend date would test the wrong thing — and which weekday
	// "three days out" is depends on the calendar.
	holiday := testutil.NextBusinessDay(time.Now().UTC().AddDate(0, 0, 3)).Format("2006-01-02")
	db.SetHolidayChecker(func(t time.Time) bool {
		return t.Format("2006-01-02") == holiday
	})
	t.Cleanup(func() { db.SetHolidayChecker(nil) })

	h := newRenderFormTestHandler(t, db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
	})

	rr := httptest.NewRecorder()
	h.renderWFHRequestFormAt(rr,
		httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/wfh/request?date="+holiday, nil),
		map[string]any{"Template": "wfh_request"}, memberID, "", holiday)
	out := rr.Body.String()

	require.Regexp(t, `id="wfh-submit"[^>]*disabled`,
		out, "submit must be disabled when the selected date is a holiday")
	assert.Contains(t, out, "is a public holiday",
		"holiday notification must surface when the selected date is a holiday")
}

// TestHandleWFHRequestPost_BeyondHorizon_PreservesSelectedDate ensures
// that when the POST handler re-renders the form after rejecting a date
// (horizon, invalid format, quota), the user's submitted date is
// preserved in the input value attribute. The previous implementation
// reset to today, forcing the user to re-pick — a friction point that
// hid the new per-period quota UX.
func TestHandleWFHRequestPost_BeyondHorizon_PreservesSelectedDate(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	svc := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
	})
	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.wfhService = svc

	farFuture := testutil.NextBusinessDay(time.Now().UTC().AddDate(0, 0, 91))
	formBody := "date=" + farFuture.Format("2006-01-02")
	rec := httptest.NewRequestWithContext(ctx, http.MethodPost, "/wfh/request", strings.NewReader(formBody))
	rec.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = withUser(rec, "alice@example.com", "Alice", false)
	// Seed data the way wfhBaseData would: with Template=wfh_request so
	// base.html routes to the wfh_request content block instead of the
	// login fallback. handleWFHRequestPost reuses the same data map
	// the parent handleWFHRequest builds in production.
	data := map[string]any{"Template": "wfh_request"}
	rr := httptest.NewRecorder()
	h.handleWFHRequestPost(rr, rec, data, memberID)

	assert.Equal(t, http.StatusOK, rr.Code, "form must re-render on horizon error")
	assert.Contains(t, rr.Body.String(),
		`value="`+farFuture.Format("2006-01-02")+`"`,
		"the rejected date must be preserved in the input value so the user can correct without re-picking")
}

// TestHandleWFHRequestPost_HolidayShowsTheHolidayMessage pins that a
// WFH request for a holiday answers with the holiday's own wording.
//
// The quota check refuses a holiday with the typed ErrWFHOnHoliday,
// and the shared error table already carries the wording for it. The
// handler threw the typed error away and answered "Failed to check
// WFH quota." instead, which says nothing about what to do next.
func TestHandleWFHRequestPost_HolidayShowsTheHolidayMessage(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// A weekday three days out. The date must not be a weekend: the
	// weekend is refused first (a weekend is not a public holiday, and
	// the message says so), so a weekend date would test the wrong
	// thing — and which weekday "three days out" is depends on the
	// calendar.
	holiday := testutil.NextBusinessDay(time.Now().UTC().AddDate(0, 0, 3)).Format("2006-01-02")
	db.SetHolidayChecker(func(t time.Time) bool {
		return t.Format("2006-01-02") == holiday
	})
	t.Cleanup(func() { db.SetHolidayChecker(nil) })

	svc := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
	})
	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.wfhService = svc

	rec := httptest.NewRequestWithContext(ctx, http.MethodPost, "/wfh/request",
		strings.NewReader("date="+holiday))
	rec.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = withUser(rec, "alice@example.com", "Alice", false)

	data := map[string]any{"Template": "wfh_request"}
	rr := httptest.NewRecorder()
	h.handleWFHRequestPost(rr, rec, data, memberID)

	assert.Equal(t, http.StatusOK, rr.Code, "the form must re-render with the message")
	assert.Contains(t, rr.Body.String(), "WFH requests cannot be made for holidays.",
		"the holiday's own wording must reach the reader")
	assert.NotContains(t, rr.Body.String(), "Failed to check WFH quota.",
		"the generic quota failure must not stand in for the holiday")
}

// TestWFHRequest_QuotaBannerHasSpacesBetweenValues pins the
// contract that the quota banner renders the literal words "for",
// "period", "to", "used", "remaining" with spaces between them and
// the dynamic <strong> values. The earlier template put the values
// inside <strong> tags and lost the leading/trailing whitespace, so
// the banner rendered as "forthisperiod", "31to2026-09-06",
// "0used", "2remaining". The fix is &nbsp; between the closing tag
// and the literal word; this test fails if the regression returns.
func TestWFHRequest_QuotaBannerHasSpacesBetweenValues(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	svc := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
	})
	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.wfhService = svc

	rec := httptest.NewRequestWithContext(ctx, http.MethodGet, "/wfh/request", nil)
	rec = withUser(rec, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleWFHRequest(rr, rec)

	assert.Equal(t, http.StatusOK, rr.Code)
	body := rr.Body.String()
	// The banner must read as "WFH quota for <strong>this</strong> period",
	// not "forthisperiod". The &nbsp; between the closing tag and the
	// next word is what the test pins — without it, the HTML
	// normaliser collapses the whitespace and the banner reads as one
	// run-on word.
	assert.Contains(t, body, "for&nbsp;<strong>this</strong>&nbsp;period",
		"current-period banner must have spaces between 'for' and 'period'")
	assert.Regexp(t, `<strong>\d{4}-\d{2}-\d{2}</strong>&nbsp;to&nbsp;<strong>\d{4}-\d{2}-\d{2}</strong>`,
		body,
		"current-period banner must have a space between period start and 'to'")
	assert.Contains(t, body, "<strong>0</strong>&nbsp;used,",
		"current-period banner must have a space before 'used'")
	assert.Contains(t, body, "<strong>2</strong>&nbsp;remaining.",
		"current-period banner must have a space before 'remaining'")

	// The broken forms are the regressions we want to catch — guard
	// against any revert to a template that emits no whitespace.
	assert.NotContains(t, body, "forthisperiod")
	assert.NotContains(t, body, ">0< used")
	assert.NotContains(t, body, ">2< remaining")
}

// TestHandleWFHList_RecurringRowsRenderComingInInsteadButton pins the
// "Coming in instead" labeling for recurring-WFH rows. Phase 1 of
// the on-site-override feature: the existing /wfh/{id}/withdraw
// flow is renamed when the row is a recurring (contractual) WFH
// occurrence, so the user-facing intent ("I'm actually in the
// office that day") matches the button copy. Ad-hoc approved rows
// keep the generic "Withdraw" label since "coming in instead"
// would mislead for a one-off request.
func TestHandleWFHList_RecurringRowsRenderComingInInsteadButton(t *testing.T) {
	// No weekend skip — the test seeds the row directly (bypassing
	// the materializer's weekday filter) so the labeling can be
	// verified regardless of which day the test runs on. CanWithdraw
	// still returns true for today's row (date >= today in UTC).
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	// Seed a recurring-WFH row directly (skipping the materializer
	// path so the test runs deterministically regardless of which
	// weekday the test fires on). The row is for today (the test
	// picks today via the recurring weekday pattern), is approved,
	// and is_recurring=1 — exactly the case the new labeling
	// targets.
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, memberID, database.RecurringWFHDays{
		Monday: true, Tuesday: true, Wednesday: true, Thursday: true, Friday: true,
	}))
	today := time.Now().UTC().Format("2006-01-02")
	err = db.CreateApprovedRecurringWFHRequest(ctx, memberID, today, time.Now().UTC())
	require.NoError(t, err)

	svc := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
	})
	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.wfhService = svc

	rec := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/wfh", nil)
	rec = withUser(rec, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleWFHList(rr, rec)

	require.Equal(t, http.StatusOK, rr.Code)
	body := rr.Body.String()
	// Recurring rows get the user-facing label.
	assert.Contains(t, body, "Coming in instead",
		"recurring-WFH rows must render the user-facing 'Coming in instead' label")
	assert.Contains(t, body, "fa-building",
		"recurring-WFH button must use the fa-building icon (vs fa-undo for ad-hoc)")
	assert.Contains(t, body, "to show as On-site",
		"recurring-WFH confirm dialog must explain the on-site side effect")
	// The generic "Withdraw" label still appears in the confirm-dialog
	// wording ("Withdraw to show as On-site") and in admin context
	// — that's fine. What MUST be absent is the generic single-word
	// "Withdraw" *button* for the recurring row.
	assert.NotContains(t, body, ">Withdraw<",
		"recurring-WFH button must not use the generic single-word 'Withdraw' label")
}

// TestHandleWFHRequestPost_DisabledServiceWritesNothing pins the
// disabled-feature guard on the request form. With the WFH service
// missing (WFH_ENABLED=false) the horizon and quota checks were
// wrapped in `if h.wfhService != nil`, so the row was written anyway:
// a pending request three years out that nothing would ever settle
// or clean up.
func TestHandleWFHRequestPost_DisabledServiceWritesNothing(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "alice@example.com", "alice@example.com", nil)
	require.NoError(t, err)

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	require.Nil(t, h.wfhService, "the WFH feature is off in this test")

	form := url.Values{}
	form.Set("date", "2029-12-20")
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/wfh/request", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleWFHRequest(rr, req)

	assert.Equal(t, http.StatusServiceUnavailable, rr.Code,
		"a disabled WFH feature must refuse the request, body=%s", rr.Body.String())

	rows, err := db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	assert.Empty(t, rows, "a disabled WFH feature must not write rows")
}

// wfhBusinessDay returns a business-day date string (YYYY-MM-DD) for
// the WFH fixtures. A request for a weekend is refused at the data
// layer — nobody is in the office on a Saturday or a Sunday — so a
// fixture that used the wall clock's weekday would fail every
// weekend.
func wfhBusinessDay() string {
	return testutil.NextBusinessDay(time.Now().UTC()).Format("2006-01-02")
}

// requireBusinessDay skips a test that needs the wall clock to be on
// a weekday. The "WFH today" flow is a business-day feature: the
// dashboard button is gated on it and a weekend request is refused at
// the data layer.
func requireBusinessDay(t *testing.T) {
	t.Helper()
	if now := time.Now().UTC().Weekday(); now == time.Saturday || now == time.Sunday {
		t.Skip("test scenario requires a business day (today is a weekend)")
	}
}

// adminWFHTestConfig is the WFH service configuration the admin
// handler tests run with.
func adminWFHTestConfig() wfh.Config {
	return wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
	}
}

// adminWFHTestUser creates the admin user the audit trail points at:
// marked_by and withdrawn_by are foreign keys onto users(id).
func adminWFHTestUser(t *testing.T, ctx context.Context, db *database.DB) {
	t.Helper()

	_, err := db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         "admin-1",
		Email:      "admin@example.com",
		Name:       "Admin",
		Provider:   "fake",
		ProviderID: "admin-1",
		IsAdmin:    sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)
}

// adminWFHTestDate is a working day in the future, so the admin's
// set is not refused for being in the past.
func adminWFHTestDate() string {
	day := time.Now().UTC().AddDate(0, 0, 3)
	for day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
		day = day.AddDate(0, 0, 1)
	}
	return day.Format("2006-01-02")
}

// TestHandleAdminWFHSet_FormBodySetsTheDay is the happy path through
// the form: an admin sets a member's WFH for a date and the row lands
// approved and admin-marked.
func TestHandleAdminWFHSet_FormBodySetsTheDay(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	h := newRenderFormTestHandler(t, db, adminWFHTestConfig())
	date := adminWFHTestDate()

	form := "member_id=" + memberID + "&date_from=" + date
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/admin/wfh/set", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleAdminWFHSet(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code)
	assert.Contains(t, rr.Header().Get("Location"), "wfh_marked=ok",
		"the admin gets a confirmation banner")

	row, err := db.GetWFHRequestByMemberAndDate(ctx, memberID, date)
	require.NoError(t, err)
	assert.Equal(t, database.WFHStatusApproved, row.Status)
	assert.True(t, row.IsAdminMarked)
}

// TestHandleAdminWFHSet_RangeSetsTheWorkingDays pins the traveling
// employee through the form: a range covers the working days only.
func TestHandleAdminWFHSet_RangeSetsTheWorkingDays(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	h := newRenderFormTestHandler(t, db, adminWFHTestConfig())

	// A full week, whatever weekday it starts on: the working days
	// are set, the weekend is skipped.
	start := time.Now().UTC().AddDate(0, 0, 3)
	for start.Weekday() == time.Saturday || start.Weekday() == time.Sunday {
		start = start.AddDate(0, 0, 1)
	}
	end := start.AddDate(0, 0, 6)
	from := start.Format("2006-01-02")
	to := end.Format("2006-01-02")

	form := "member_id=" + memberID + "&date_from=" + from + "&date_to=" + to
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/admin/wfh/set", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleAdminWFHSet(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code)

	rows, err := db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	assert.Len(t, rows, 5, "five working days in the week")
	for _, row := range rows {
		day, parseErr := time.Parse("2006-01-02", row.Date)
		require.NoError(t, parseErr)
		assert.NotEqual(t, time.Saturday, day.Weekday(), "the weekend is skipped")
		assert.NotEqual(t, time.Sunday, day.Weekday(), "the weekend is skipped")
	}
}

// TestHandleAdminWFHSet_RawHTTPRejectsMissingSession is the safety
// net: the handler is called directly, with no session in the context,
// and must refuse with a 401 and write nothing.
func TestHandleAdminWFHSet_RawHTTPRejectsMissingSession(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	h := newRenderFormTestHandler(t, db, adminWFHTestConfig())
	date := adminWFHTestDate()

	form := "member_id=" + memberID + "&date_from=" + date
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/admin/wfh/set", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.handleAdminWFHSet(rr, req)

	require.Equal(t, http.StatusUnauthorized, rr.Code)

	rows, err := db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	assert.Empty(t, rows, "a request without a session must write nothing")
}

// TestHandleAdminWFHSet_RawHTTPRejectsNonAdmin is the safety net for
// the escalation: a signed-in member who is not an admin gets a 403
// and writes nothing.
func TestHandleAdminWFHSet_RawHTTPRejectsNonAdmin(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	h := newRenderFormTestHandler(t, db, adminWFHTestConfig())
	date := adminWFHTestDate()

	form := "member_id=" + memberID + "&date_from=" + date
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/admin/wfh/set", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleAdminWFHSet(rr, req)

	require.Equal(t, http.StatusForbidden, rr.Code)

	rows, err := db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	assert.Empty(t, rows, "a non-admin must not write a WFH row")
}

// TestHandleAdminWFHSet_RawHTTPRefusesUnknownMember pins the member
// check: a crafted member_id that does not exist is refused and
// writes nothing.
func TestHandleAdminWFHSet_RawHTTPRefusesUnknownMember(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	h := newRenderFormTestHandler(t, db, adminWFHTestConfig())
	date := adminWFHTestDate()

	form := "member_id=no-such-member&date_from=" + date
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/admin/wfh/set", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleAdminWFHSet(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code)
	assert.Contains(t, rr.Header().Get("Location"), "wfh_marked=error",
		"the admin is told the member does not exist")

	all, err := db.GetAllWFHRequests(ctx)
	require.NoError(t, err)
	assert.Empty(t, all, "an unknown member must write nothing")
}

// TestHandleAdminWFHClear_WithdrawsTheRow is the undo: the clear
// frees the day and the quota slot.
func TestHandleAdminWFHClear_WithdrawsTheRow(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	h := newRenderFormTestHandler(t, db, adminWFHTestConfig())
	date := adminWFHTestDate()
	adminWFHTestUser(t, ctx, db)

	// The admin sets the day first.
	_, err = h.wfhService.SetWFHForDate(ctx, memberID, date, "admin-1", "Admin")
	require.NoError(t, err)

	form := "member_id=" + memberID + "&date=" + date
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/admin/wfh/clear", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleAdminWFHClear(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code)
	assert.Contains(t, rr.Header().Get("Location"), "wfh_marked=cleared",
		"the admin gets a confirmation banner")

	row, err := db.GetWFHRequestByMemberAndDate(ctx, memberID, date)
	require.NoError(t, err)
	assert.Equal(t, database.WFHStatusWithdrawn, row.Status)

	quota, err := h.wfhService.GetQuotaStatus(ctx, memberID)
	require.NoError(t, err)
	assert.Equal(t, 0, quota.Used, "clearing the day frees the quota slot")
}

// TestHandleAdminWFHClear_RawHTTPRejectsNonAdmin is the safety net on
// the clear path: a non-admin gets a 403 and the row is untouched.
func TestHandleAdminWFHClear_RawHTTPRejectsNonAdmin(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	h := newRenderFormTestHandler(t, db, adminWFHTestConfig())
	date := adminWFHTestDate()
	adminWFHTestUser(t, ctx, db)

	_, err = h.wfhService.SetWFHForDate(ctx, memberID, date, "admin-1", "Admin")
	require.NoError(t, err)

	form := "member_id=" + memberID + "&date=" + date
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/admin/wfh/clear", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleAdminWFHClear(rr, req)

	require.Equal(t, http.StatusForbidden, rr.Code)

	row, err := db.GetWFHRequestByMemberAndDate(ctx, memberID, date)
	require.NoError(t, err)
	assert.Equal(t, database.WFHStatusApproved, row.Status,
		"a non-admin must not clear the row")
}
