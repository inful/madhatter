package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// postSubscribeCalendar performs a raw POST against the API router —
// the shape a `curl` request has, with a session cookie and no help
// from the templates. It returns the recorder so the test can read
// the body.
func postSubscribeCalendar(t *testing.T, server *Server, sessionToken, memberID string) *httptest.ResponseRecorder {
	t.Helper()

	body := fmt.Sprintf(`{"member_id":%q}`, memberID)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/calendar/subscribe", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if sessionToken != "" {
		req.Header.Set("Cookie", "session_token="+sessionToken)
	}
	req.Host = "rota.example.com"

	w := httptest.NewRecorder()
	server.router.ServeHTTP(w, req)
	return w
}

// decodeSubscribeBody reads the subscribe response body.
func decodeSubscribeBody(t *testing.T, w *httptest.ResponseRecorder) SubscribeCalendarOutput {
	t.Helper()
	var out SubscribeCalendarOutput
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out.Body))
	return out
}

// TestSubscribeCalendar_NonAdminCoercedToOwnMember pins the
// create-with-owner rule for the calendar subscription endpoint. A
// non-admin that posts somebody else's member id gets a subscription
// for their OWN member — the ICS feed is public, so a token minted
// for a colleague leaks their rota.
func TestSubscribeCalendar_NonAdminCoercedToOwnMember(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	token := sessionTokenFor(t, server, "alice@example.com", false)

	w := postSubscribeCalendar(t, server, token, bobID)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	out := decodeSubscribeBody(t, w)
	require.NotEmpty(t, out.Body.Token)

	subs, err := server.db.GetSubscriptionsByMemberID(ctx, aliceID)
	require.NoError(t, err)
	require.Len(t, subs, 1, "the subscription must belong to the caller")

	bobSubs, err := server.db.GetSubscriptionsByMemberID(ctx, bobID)
	require.NoError(t, err)
	assert.Empty(t, bobSubs, "a non-admin must not mint a feed token for another member")
}

// TestSubscribeCalendar_AdminMaySubscribeForAnotherMember pins the
// admin exception: an admin creates the subscription on a member's
// behalf, exactly like the admin-only web form.
func TestSubscribeCalendar_AdminMaySubscribeForAnotherMember(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	bobID, err := server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	token := sessionTokenFor(t, server, "admin@example.com", true)

	w := postSubscribeCalendar(t, server, token, bobID)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	subs, err := server.db.GetSubscriptionsByMemberID(ctx, bobID)
	require.NoError(t, err)
	assert.Len(t, subs, 1, "an admin may create a subscription for another member")
}

// TestSubscribeCalendar_CalendarURLUsesRequestHost pins the calendar
// URL the client receives: it must point at the host the client
// actually talked to. A hardcoded localhost makes the feed unusable
// for every deployment that is not on the developer's laptop.
func TestSubscribeCalendar_CalendarURLUsesRequestHost(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	token := sessionTokenFor(t, server, "admin@example.com", true)

	w := postSubscribeCalendar(t, server, token, aliceID)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	out := decodeSubscribeBody(t, w)
	assert.True(t, strings.HasPrefix(out.Body.CalendarURL, "http://rota.example.com/api/v1/calendar/"),
		"the calendar URL must use the request's host, got %q", out.Body.CalendarURL)
}

// TestSubscribeCalendar_CalendarURLHonoursForwardedHeaders pins the
// reverse-proxy case: the TLS termination lives on the proxy, so the
// forwarded headers are the only place the public origin shows up.
func TestSubscribeCalendar_CalendarURLHonoursForwardedHeaders(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	token := sessionTokenFor(t, server, "admin@example.com", true)

	body := fmt.Sprintf(`{"member_id":%q}`, aliceID)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/calendar/subscribe", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", "session_token="+token)
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-Host", "public.example.com")
	req.Host = "rota.internal:8080"

	w := httptest.NewRecorder()
	server.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	out := decodeSubscribeBody(t, w)
	assert.True(t, strings.HasPrefix(out.Body.CalendarURL, "https://public.example.com/api/v1/calendar/"),
		"the calendar URL must use the forwarded origin, got %q", out.Body.CalendarURL)
}

// TestCalendarICS_TouchesSubscription pins that fetching the feed
// through the API records the use. Without the touch, a subscription
// that is only ever read by an API client looks unused and is
// collected by the stale-subscription cleanup.
func TestCalendarICS_TouchesSubscription(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	token, err := server.db.CreateCalendarSubscription(ctx, memberID)
	require.NoError(t, err)

	subs, err := server.db.GetSubscriptionsByMemberID(ctx, memberID)
	require.NoError(t, err)
	require.Len(t, subs, 1)
	require.Nil(t, subs[0].LastUsedAt, "precondition: the subscription is unused")

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/calendar/"+token+"/ics", nil)
	w := httptest.NewRecorder()
	server.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	subs, err = server.db.GetSubscriptionsByMemberID(ctx, memberID)
	require.NoError(t, err)
	require.Len(t, subs, 1)
	require.NotNil(t, subs[0].LastUsedAt,
		"an ICS fetch through the API must record the use of the subscription")
}

// TestSubscribeCalendar_RequiresAuthentication pins the 401 for a
// request without a session.
func TestSubscribeCalendar_RequiresAuthentication(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	w := postSubscribeCalendar(t, server, "", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}
