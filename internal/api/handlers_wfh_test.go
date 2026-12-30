package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWFHAPI_RequestInvalidDate_Returns422(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	sessionToken, err := server.createTestSession(ctx)
	require.NoError(t, err)

	_, err = server.db.AddTeamMember(ctx, "Test User", "test@example.com", nil)
	require.NoError(t, err)

	api := humatest.Wrap(t, server.api)
	resp := api.Post("/api/v1/wfh", map[string]string{"date": "not-a-date"}, "Cookie: session_token="+sessionToken)

	assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
}

// TestWFHAPI_RequestOnAWeekend_Returns422 pins that a weekend request
// is a client error, not a server fault.
//
// The quota check returns ErrWFHOnWeekend for a Saturday, and the
// handler named two sentinels by hand: the weekend one fell through
// to the generic branch and answered 500 — with the error tracker
// reporting every Saturday request as a server bug.
func TestWFHAPI_RequestOnAWeekend_Returns422(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	sessionToken, err := server.createTestSession(ctx)
	require.NoError(t, err)

	_, err = server.db.AddTeamMember(ctx, "Test User", "test@example.com", nil)
	require.NoError(t, err)

	// The next Saturday.
	now := time.Now().UTC()
	saturday := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	for saturday.Weekday() != time.Saturday {
		saturday = saturday.AddDate(0, 0, 1)
	}

	api := humatest.Wrap(t, server.api)
	resp := api.Post("/api/v1/wfh", map[string]string{"date": saturday.Format("2006-01-02")}, "Cookie: session_token="+sessionToken)

	assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
	assert.Contains(t, resp.Body.String(), "weekends",
		"the answer must name the weekend, not a server fault")
}

func TestWFHAPI_GetByDateInvalidDate_Returns422(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	sessionToken, err := server.createTestSession(context.Background())
	require.NoError(t, err)

	api := humatest.Wrap(t, server.api)
	resp := api.Get("/api/v1/wfh/date/not-a-date", "Cookie: session_token="+sessionToken)

	assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
}

func TestWFHAPI_ResolveMemberID_DBFailureReturns500(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	require.NoError(t, server.db.Close())

	_, err := server.resolveMemberID(ctx)
	require.Error(t, err)

	var statusErr huma.StatusError
	require.ErrorAs(t, err, &statusErr)
	assert.Equal(t, http.StatusInternalServerError, statusErr.GetStatus())
}

func TestWFHAPI_RequestBeyondHorizon_Returns422(t *testing.T) {
	// Set a 90-day horizon so we can easily test the boundary.
	t.Setenv("WFH_REQUEST_HORIZON_DAYS", "90")
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	sessionToken, err := server.createTestSession(ctx)
	require.NoError(t, err)

	_, err = server.db.AddTeamMember(ctx, "Test User", "test@example.com", nil)
	require.NoError(t, err)

	// Submit a date one day beyond the horizon — tight off-by-one boundary.
	farFuture := testutil.NextBusinessDay(time.Now().UTC().AddDate(0, 0, 91))
	api := humatest.Wrap(t, server.api)
	resp := api.Post("/api/v1/wfh", map[string]string{"date": farFuture.Format("2006-01-02")}, "Cookie: session_token="+sessionToken)

	assert.Equal(t, http.StatusUnprocessableEntity, resp.Code)
	assert.Contains(t, resp.Body.String(), "limited number of days in advance", "response body must name the horizon error")
}

// TestWFHAPI_RequestWithFeatureDisabled_Refuses pins the feature
// switch: with WFH_ENABLED=false the service is not built, so the
// request must be refused with 503 — the same answer the sibling
// report-today endpoint gives. Writing a row anyway would bypass the
// horizon and quota checks the service performs.
func TestWFHAPI_RequestWithFeatureDisabled_Refuses(t *testing.T) {
	t.Setenv("WFH_ENABLED", "false")

	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	sessionToken, err := server.createTestSession(ctx)
	require.NoError(t, err)

	memberID, err := server.db.AddTeamMember(ctx, "Test User", "test@example.com", nil)
	require.NoError(t, err)

	api := humatest.Wrap(t, server.api)
	resp := api.Post("/api/v1/wfh", map[string]string{"date": "2099-01-01"}, "Cookie: session_token="+sessionToken)

	assert.Equal(t, http.StatusServiceUnavailable, resp.Code)

	rows, err := server.db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	assert.Empty(t, rows, "a refused request must not write a row")
}

// TestSettleWFH_RequiresASessionLogin pins that the settle endpoint
// refuses a bearer token.
//
// The OpenAPI declaration says sessionAuth for this endpoint and
// nothing else, but the handler only checked the admin flag -- and an
// admin's bearer token carries it. The token endpoints have always
// refused a bearer token for the same reason: a token that leaked
// must not be able to drive the queue.
func TestSettleWFH_RequiresASessionLogin(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	sessionToken, err := server.createTestSession(ctx)
	require.NoError(t, err)

	// Mint a bearer token for the admin.
	sessionCookie := &http.Cookie{Name: "session_token", Value: sessionToken, Path: "/", HttpOnly: true, Secure: false, SameSite: http.SameSiteLaxMode} //nolint:gosec // G124 false positive: cookie has all required security attributes
	w := doJSONRequest(t, server, http.MethodPost, "/api/v1/tokens/generate",
		map[string]any{"name": "settle"}, nil,
		[]*http.Cookie{sessionCookie})
	require.Equal(t, http.StatusOK, w.Code)

	var tokenResp struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tokenResp))
	require.NotEmpty(t, tokenResp.Token)

	// The bearer token must not settle.
	w = doJSONRequest(t, server, http.MethodPost, "/api/v1/wfh/settle", nil,
		map[string]string{"Authorization": "Bearer " + tokenResp.Token}, nil)
	assert.Equal(t, http.StatusForbidden, w.Code,
		"the settle endpoint is session-only")
}

// TestWFHAPI_ListExposesOriginField is the Step 19 regression test
// for plans/assigned-wfh-plan.md: the /api/v1/wfh response MUST
// surface each row's Origin so API consumers can distinguish
// self-requested (ad_hoc), system-assigned (assigned), swap-target
// (swap), and recurring WFH rows. A future refactor that drops
// or renames the field would silently break dashboard / calendar
// tools that branch on it.
//
// The wire shape is the source of truth here — the response is
// parsed as raw JSON, not the typed Go struct, so a dropped json
// tag would surface as missing-from-JSON rather than silently
// passing through a Go-zero-value.
func TestWFHAPI_ListExposesOriginField(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	sessionToken, err := server.createTestSession(ctx)
	require.NoError(t, err)

	memberID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// Two rows on different future business days — one with the
	// default empty origin (self-requested shape) and one with
	// Origin="assigned" seeded via raw SQL so the test can pin
	// that non-empty values pass through verbatim, not just
	// structurally present. Use testutil.NextBusinessDays so the
	// two dates are guaranteed distinct across every weekday —
	// NextBusinessDay(today+K) collapses to the same Monday when
	// today is Friday and K crosses the weekend.
	dates := testutil.NextBusinessDays(time.Now().UTC(), 2)
	require.GreaterOrEqual(t, len(dates), 2,
		"need at least two distinct future business days; today=%s", time.Now().UTC().Format("2006-01-02"))
	adHocDate := dates[0].Format("2006-01-02")
	_, err = server.db.CreateWFHRequest(ctx, memberID, adHocDate)
	require.NoError(t, err)

	assignedDate := dates[1].Format("2006-01-02")
	assignedID, err := server.db.CreateWFHRequest(ctx, memberID, assignedDate)
	require.NoError(t, err)
	// Promote the row to Origin="assigned" via raw SQL — there is
	// no public SetOrigin helper (the column is set by the picker
	// and the swap-accept path, both of which are outside this
	// test's scope). The ExecContext path is the same one
	// CreateAssignedApprovedWFHRequest uses internally.
	_, err = server.db.ExecContext(ctx,
		"UPDATE wfh_requests SET origin = ? WHERE id = ?",
		"assigned", assignedID.ID)
	require.NoError(t, err)

	api := humatest.Wrap(t, server.api)
	resp := api.Get("/api/v1/wfh", "Cookie: session_token="+sessionToken)
	require.Equal(t, http.StatusOK, resp.Code)

	var body struct {
		Requests []map[string]any `json:"requests"`
	}
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &body))
	require.Len(t, body.Requests, 2)

	byDate := map[string]map[string]any{}
	for _, r := range body.Requests {
		byDate[r["date"].(string)] = r
	}
	for _, c := range []struct {
		date   string
		origin string
	}{
		{adHocDate, "ad_hoc"},
		{assignedDate, "assigned"},
	} {
		row, ok := byDate[c.date]
		require.True(t, ok, "row for date %s must be present", c.date)
		_, hasOrigin := row["origin"]
		require.True(t, hasOrigin,
			"row for date %s must surface the origin JSON field (got %+v)", c.date, row)
		require.Equal(t, c.origin, row["origin"],
			"row for date %s must surface origin=%q verbatim (got %q)",
			c.date, c.origin, row["origin"])
	}
}
