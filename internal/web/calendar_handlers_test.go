package web

import (
	"context"
	"crypto/tls"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/wfh"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetSubscriptionURLs_IncludesTeamCalendarLinks(t *testing.T) {
	req := &http.Request{Host: "example.com", Header: make(http.Header)}
	data := map[string]any{}

	setSubscriptionURLs(req, "test-token", data)

	assert.Equal(t, "http://example.com/calendar/test-token/team.ics", data["TeamCalendarURL"])
	assert.Equal(t, "webcal://example.com/calendar/test-token/team.ics", string(data["TeamCalendarWebcalURL"].(template.URL)))
	assert.Contains(t, string(data["TeamCalendarOutlookURL"].(template.URL)), "name=HAT+Days+%28Rest+of+Team%29")
	assert.Contains(t, string(data["TeamCalendarGoogleURL"].(template.URL)), "cid=webcal%3A%2F%2Fexample.com%2Fcalendar%2Ftest-token%2Fteam.ics")
}

// TestPublicOrigin_PrefersTheConfiguredOrigin pins that the
// configured origin wins over the request's own host.
//
// The subscription URLs carry the member's feed token, and a host the
// client chose would point that token at another origin. The
// operator tells the app which origin the team visits.
func TestPublicOrigin_PrefersTheConfiguredOrigin(t *testing.T) {
	t.Setenv("NOTIFY_PUBLIC_BASE_URL", "https://rota.example.com")

	req := &http.Request{Host: "internal:8080", Header: make(http.Header)}
	assert.Equal(t, "https://rota.example.com", PublicOrigin(req))

	// A trailing slash does not double up.
	t.Setenv("NOTIFY_PUBLIC_BASE_URL", "https://rota.example.com/")
	assert.Equal(t, "https://rota.example.com", PublicOrigin(req))
}

// TestPublicOrigin_FallsBackToTheRequest pins that a deployment that
// has not configured an origin still gets the origin it talked to.
func TestPublicOrigin_FallsBackToTheRequest(t *testing.T) {
	t.Setenv("NOTIFY_PUBLIC_BASE_URL", "")

	req := &http.Request{Host: "example.com", Header: make(http.Header)}
	assert.Equal(t, "http://example.com", PublicOrigin(req))
}

func TestBaseURLFromRequest_TLS(t *testing.T) {
	req := &http.Request{Host: "example.com"}
	req.TLS = &tls.ConnectionState{}

	assert.Equal(t, "https://example.com", BaseURLFromRequest(req))
}

func TestBaseURLFromRequest_XForwardedProtoAndHost(t *testing.T) {
	req := &http.Request{Host: "internal:8080", RemoteAddr: "10.0.0.7:54321", Header: make(http.Header)}
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-Host", "public.example.com")

	assert.Equal(t, "https://public.example.com", BaseURLFromRequest(req))
}

// TestBaseURLFromRequest_IgnoresAForwardedHostWithoutAProxyMarker
// pins that a client cannot choose the host of the URLs the app hands
// out.
//
// The subscription URLs carry the member's feed token, and the host
// decides where that token goes. A client that reaches the app
// directly can send X-Forwarded-Host itself; without a proxy in
// front of the server that wrote it, the claim is not read.
func TestBaseURLFromRequest_IgnoresAForwardedHostWithoutAProxyMarker(t *testing.T) {
	req := &http.Request{Host: "example.com", Header: make(http.Header)}
	req.Header.Set("X-Forwarded-Host", "elsewhere.example.com")

	assert.Equal(t, "http://example.com", BaseURLFromRequest(req),
		"the host must come from the request the client actually made")
}

// TestBaseURLFromRequest_IgnoresAForwardedHostFromAClient pins the
// stronger rule: the proxy marker is not the proof.
//
// A client that reaches the app directly can send X-Forwarded-For as
// well, so the marker it carries proves nothing. The PEER is the
// proof: a peer on the private network is the proxy the app
// documents, a public peer is a client.
func TestBaseURLFromRequest_IgnoresAForwardedHostFromAClient(t *testing.T) {
	req := &http.Request{Host: "internal:8080", RemoteAddr: "203.0.113.9:54321", Header: make(http.Header)}
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	req.Header.Set("X-Forwarded-Host", "elsewhere.example.com")

	assert.Equal(t, "http://internal:8080", BaseURLFromRequest(req),
		"a client must not choose the host the feed token is handed to")
}

// TestBaseURLFromRequest_IgnoresTheForwardedHeaderFromAClient pins
// the same rule for the RFC 7239 header, which had no guard at all.
func TestBaseURLFromRequest_IgnoresTheForwardedHeaderFromAClient(t *testing.T) {
	req := &http.Request{Host: "internal:8080", RemoteAddr: "203.0.113.9:54321", Header: make(http.Header)}
	req.Header.Set("Forwarded", "for=203.0.113.9;proto=https;host=elsewhere.example.com")

	assert.Equal(t, "https://internal:8080", BaseURLFromRequest(req),
		"a client must not choose the host the feed token is handed to")
}

func TestBaseURLFromRequest_Forwarded(t *testing.T) {
	req := &http.Request{Host: "internal:8080", RemoteAddr: "10.0.0.7:54321", Header: make(http.Header)}
	req.Header.Set("Forwarded", "for=1.2.3.4;proto=https;host=forwarded.example.com")

	assert.Equal(t, "https://forwarded.example.com", BaseURLFromRequest(req))
}

func TestOutlookSubscriptionURL_UsesHTTPSAndName(t *testing.T) {
	result := outlookSubscriptionURL("http://example.com", "/calendar/test-token/ics", "Support rota")
	parsed, err := url.Parse(string(result))
	require.NoError(t, err)
	assert.Equal(t, "https", parsed.Scheme)
	assert.Equal(t, "outlook.office.com", parsed.Host)
	assert.Equal(t, "/calendar/0/addfromweb", parsed.Path)

	query := parsed.Query()
	assert.Equal(t, "Support rota", query.Get("name"))
	assert.Equal(t, "https://example.com/calendar/test-token/ics", query.Get("url"))
	assert.Empty(t, query.Get("path"))
	assert.Empty(t, query.Get("rru"))
}

func TestGoogleSubscriptionURL_UsesCIDWithWebcalURL(t *testing.T) {
	result := googleSubscriptionURL("http://example.com", "/calendar/test-token/ics")
	parsed, err := url.Parse(string(result))
	require.NoError(t, err)
	assert.Equal(t, "https", parsed.Scheme)
	assert.Equal(t, "calendar.google.com", parsed.Host)
	assert.Equal(t, "/calendar/render", parsed.Path)

	query := parsed.Query()
	assert.Equal(t, "webcal://example.com/calendar/test-token/ics", query.Get("cid"))
}

func newCalendarTestHandler(t *testing.T, db *database.DB) *Handler {
	t.Helper()
	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	return h
}

// doCalendar issues a GET through the handler's router so chi URL
// params are populated. Returns the recorded response.
func doCalendar(t *testing.T, h *Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil)
	rr := httptest.NewRecorder()
	h.Router().ServeHTTP(rr, req)
	return rr
}

// calendarFeedToken pulls the feed token out of a rendered calendar
// page: the URLs carry it as /calendar/<token>/ics.
func calendarFeedToken(t *testing.T, body string) string {
	t.Helper()
	match := regexp.MustCompile(`/calendar/([0-9a-f-]{36})/ics`).FindStringSubmatch(body)
	require.Len(t, match, 2, "the page must carry a feed token, body=%s", body)
	return match[1]
}

// TestHandleCalendarAdminPost_ReusesTheMembersSubscription pins that
// the admin's "create subscription" button mints one feed per member,
// not one per click.
//
// Every subscription row is a live, publicly-readable URL whose token
// is the only auth, and the rows are reaped 90 days later. The member
// path already reuses the member's own subscription; the admin path
// created a new one on every click.
func TestHandleCalendarAdminPost_ReusesTheMembersSubscription(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()
	h := newCalendarTestHandler(t, db)

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	post := func() *httptest.ResponseRecorder {
		form := url.Values{"member_id": {memberID}}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/calendar",
			strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req = withUser(req, "admin@example.com", "Admin", true)
		rr := httptest.NewRecorder()
		h.handleCalendar(rr, req)
		return rr
	}

	first := post()
	require.Equal(t, http.StatusOK, first.Code, "body=%s", first.Body.String())
	second := post()
	require.Equal(t, http.StatusOK, second.Code, "body=%s", second.Body.String())

	subs, err := db.GetSubscriptionsByMemberID(ctx, memberID)
	require.NoError(t, err)
	require.Len(t, subs, 1,
		"two admin POSTs must leave one subscription row, got %d", len(subs))

	assert.Equal(t, subs[0].Token, calendarFeedToken(t, first.Body.String()),
		"the first POST must hand out the member's feed token")
	assert.Equal(t, subs[0].Token, calendarFeedToken(t, second.Body.String()),
		"the second POST must hand out the same feed token")
}

func TestHandleMeetingsDayHTML_BusinessDayRendersMeeting(t *testing.T) {
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()
	h := newCalendarTestHandler(t, db)

	ctx := context.Background()
	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	memberID, err := db.AddTeamMember(ctx, "Token Owner", "token@example.com", nil)
	require.NoError(t, err)
	token, err := db.CreateCalendarSubscription(ctx, memberID)
	require.NoError(t, err)
	_ = ctx

	// Tuesday 2026-01-13 is a business day.
	rr := doCalendar(t, h, "/calendar/"+token+"/meetings/2026-01-13.html")

	assert.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	assert.Contains(t, body, "Morning Shuffle")
	assert.Contains(t, body, "2026-01-13")
}

func TestHandleMeetingsDayHTML_WeekendShowsEmptyState(t *testing.T) {
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()
	h := newCalendarTestHandler(t, db)

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Token Owner", "token@example.com", nil)
	require.NoError(t, err)
	token, err := db.CreateCalendarSubscription(ctx, memberID)
	require.NoError(t, err)
	_ = ctx

	// Saturday 2026-01-17 is a weekend.
	rr := doCalendar(t, h, "/calendar/"+token+"/meetings/2026-01-17.html")

	assert.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	assert.Contains(t, rr.Body.String(), "No meetings scheduled")
}

func TestHandleMeetingsDayHTML_InvalidDateReturns400(t *testing.T) {
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()
	h := newCalendarTestHandler(t, db)

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Token Owner", "token@example.com", nil)
	require.NoError(t, err)
	token, err := db.CreateCalendarSubscription(ctx, memberID)
	require.NoError(t, err)
	_ = ctx

	rr := doCalendar(t, h, "/calendar/"+token+"/meetings/not-a-date.html")

	assert.Equal(t, http.StatusBadRequest, rr.Code)
}

func TestHandleMeetingsDayHTML_UnknownTokenReturns404(t *testing.T) {
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()
	h := newCalendarTestHandler(t, db)

	rr := doCalendar(t, h, "/calendar/no-such-token/meetings/2026-01-13.html")

	assert.Equal(t, http.StatusNotFound, rr.Code)
}

// TestHandleCalendarICS_LeaveTemplateOverrideApplies proves the
// documented LEAVE_TEMPLATE_TEXT_PATH env var reaches the rendered
// feed. The env var was read into the calendar options, but the feed
// carried no leave events, so the operator's template never rendered
// anything.
func TestHandleCalendarICS_LeaveTemplateOverrideApplies(t *testing.T) {
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()
	h := newCalendarTestHandler(t, db)

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	leaveDate := time.Now().UTC().AddDate(0, 0, 2)
	_, err = db.CreateLeaveRecord(ctx, memberID, leaveDate.Format("2006-01-02"), leaveDate.Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)
	token, err := db.CreateCalendarSubscription(ctx, memberID)
	require.NoError(t, err)

	tmplPath := filepath.Join(t.TempDir(), "leave.txt.tmpl")
	require.NoError(t, os.WriteFile(tmplPath, []byte("CUSTOM LEAVE {{.MemberName}} is away"), 0o600))
	t.Setenv("LEAVE_TEMPLATE_TEXT_PATH", tmplPath)

	rr := doCalendar(t, h, "/calendar/"+token+"/ics")

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	assert.Contains(t, rr.Body.String(), "CUSTOM LEAVE Alice is away",
		"the operator's leave template must reach the rendered feed")
}

// TestHandleCalendarICS_DoesNotMaterialiseWFH pins that a feed
// download changes nothing.
//
// The handler wired the WFH service into the calendar as the
// materialiser, the picker and the co-presence writer, and the feed
// called them for every date in its window: a GET created recurring
// WFH rows and ran the seat-cap picker 64 times over. The WFH
// scheduler owns both; the feed reads what is there.
func TestHandleCalendarICS_DoesNotMaterialiseWFH(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	// A contractual Wednesday, and Alice is on duty that day: the
	// materialiser would insert a recurring row for it.
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, memberID, database.RecurringWFHDays{
		Wednesday: true,
	}))
	wednesday := nextWeekday(time.Now().UTC())
	_, err = db.CreateRotaAssignment(ctx, wednesday.Format("2006-01-02"), memberID, false, nil)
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

	token, err := db.CreateCalendarSubscription(ctx, memberID)
	require.NoError(t, err)

	before, err := db.GetAllWFHRequests(ctx)
	require.NoError(t, err)

	rr := doCalendar(t, h, "/calendar/"+token+"/ics")
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())

	after, err := db.GetAllWFHRequests(ctx)
	require.NoError(t, err)
	assert.Len(t, after, len(before),
		"a feed download must not create WFH rows")
}

// nextWeekday returns the next Wednesday on or after the given day.
func nextWeekday(from time.Time) time.Time {
	day := from
	for day.Weekday() != time.Wednesday {
		day = day.AddDate(0, 0, 1)
	}
	return day
}
