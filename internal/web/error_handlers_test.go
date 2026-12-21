package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/errreport"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupErrorReporting points the error tracker at a fake one for the
// duration of the test.
func setupErrorReporting(t *testing.T) *testutil.FakeTracker {
	t.Helper()
	tracker, dsn := testutil.NewFakeTracker(t)
	t.Setenv("SENTRY_DSN", dsn)
	require.NoError(t, errreport.Init())
	t.Cleanup(func() {
		t.Setenv("SENTRY_DSN", "")
		require.NoError(t, errreport.Init())
	})
	return tracker
}

// TestHandleBrowserError_ReportsTheFailure pins that a failure the
// browser reported reaches the tracker, and that the endpoint answers
// without waiting for it.
func TestHandleBrowserError_ReportsTheFailure(t *testing.T) {
	tracker := setupErrorReporting(t)
	_, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	body, err := json.Marshal(map[string]any{
		"kind":    "error",
		"message": "TypeError: Cannot read properties of undefined",
		"source":  "/static/js/dashboard.js",
		"line":    42,
		"column":  7,
		"url":     "/dashboard",
		"stack":   "at render (/static/js/dashboard.js:42:7)",
	})
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/errreport", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	h.handleBrowserError(recorder, request)

	require.Equal(t, http.StatusAccepted, recorder.Code, "the browser must not wait for the tracker")
	assert.Empty(t, recorder.Body.String(), "the endpoint says nothing back")

	tracker.Flush()
	envelopes := tracker.Received()
	require.Len(t, envelopes, 1, "the browser failure must reach the tracker")
	assert.Contains(t, envelopes[0], "frontend")
	assert.Contains(t, envelopes[0], "Cannot read properties of undefined")
}

// TestHandleBrowserError_IgnoresFieldsItDoesNotKnow pins that the
// endpoint forwards only the whitelisted fields. A payload with extra
// fields must not leak them into the event.
func TestHandleBrowserError_IgnoresFieldsItDoesNotKnow(t *testing.T) {
	tracker := setupErrorReporting(t)
	_, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	body, err := json.Marshal(map[string]any{
		"message": "boom",
		"cookie":  "session=secret",
		"secret":  "do-not-forward-me",
	})
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/errreport", strings.NewReader(string(body)))
	h.handleBrowserError(recorder, request)

	require.Equal(t, http.StatusAccepted, recorder.Code)

	tracker.Flush()
	envelopes := tracker.Received()
	require.Len(t, envelopes, 1)
	assert.NotContains(t, envelopes[0], "do-not-forward-me",
		"a field the endpoint does not know must not be forwarded")
	assert.NotContains(t, envelopes[0], "session=secret",
		"a cookie must never be forwarded")
}

// TestHandleBrowserError_RefusesAMalformedBody pins that a body that
// is not JSON is refused with a 400 — the endpoint is not a place to
// dump whatever.
func TestHandleBrowserError_RefusesAMalformedBody(t *testing.T) {
	setupErrorReporting(t)
	_, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/errreport", strings.NewReader("not json"))
	h.handleBrowserError(recorder, request)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

// TestHandleBrowserError_AttachesTheSignedInUser pins that the event
// says whose browser broke: the user id, when the browser had a
// session. The name is not attached — the id is enough to find the
// colleague.
func TestHandleBrowserError_AttachesTheSignedInUser(t *testing.T) {
	tracker := setupErrorReporting(t)
	_, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	body, err := json.Marshal(map[string]any{"message": "boom"})
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/errreport", strings.NewReader(string(body)))
	request = request.WithContext(context.WithValue(request.Context(), auth.UserContextKey,
		&sqlc.GetSessionByTokenRow{UserID: "user-42"}))
	h.handleBrowserError(recorder, request)

	tracker.Flush()
	envelopes := tracker.Received()
	require.Len(t, envelopes, 1)
	assert.Contains(t, envelopes[0], "user-42", "the event must say whose browser broke")
}

// TestErrReportRoute_NeedsNoCSRFToken pins that the browser can post
// a failure without a token. sendBeacon cannot carry a form field,
// and a failure on the login page happens before there is a session,
// so the endpoint is exempt from the CSRF check.
func TestErrReportRoute_NeedsNoCSRFToken(t *testing.T) {
	setupErrorReporting(t)
	db, cleanup := setupRouteAuditDB(t)
	defer cleanup()
	h, _ := newRouteAuditHandler(t, db)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/errreport",
		strings.NewReader(`{"message":"boom"}`))
	h.Router().ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusAccepted, recorder.Code,
		"the browser must be able to post a failure without a CSRF token")
}

// TestErrReportRoute_IsRateLimitedPerClient pins that the public
// endpoint is bounded: one client must not be able to fill the
// tracker.
func TestErrReportRoute_IsRateLimitedPerClient(t *testing.T) {
	setupErrorReporting(t)
	db, cleanup := setupRouteAuditDB(t)
	defer cleanup()
	h, _ := newRouteAuditHandler(t, db)

	router := h.Router()
	for i := range browserErrorRateBurst + 2 {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/errreport",
			strings.NewReader(`{"message":"boom"}`))
		router.ServeHTTP(recorder, request)
		if i < browserErrorRateBurst {
			require.Equal(t, http.StatusAccepted, recorder.Code, "request %d must be accepted", i)
			continue
		}
		assert.Equal(t, http.StatusTooManyRequests, recorder.Code, "the bucket must run out")
	}
}

// TestHandleBrowserError_RefusesAnOversizedBody pins the size cap: a
// body over the limit is refused, so the endpoint cannot be used to
// push megabytes into the tracker.
//
// The body is valid JSON on purpose: a body that is not JSON at all
// is refused with a 400 before the size is ever reached, and this
// test is about the cap.
func TestHandleBrowserError_RefusesAnOversizedBody(t *testing.T) {
	setupErrorReporting(t)
	_, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	big := `{"message":"` + strings.Repeat("x", maxBrowserErrorBody) + `"}`
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/errreport", strings.NewReader(big))
	h.handleBrowserError(recorder, request)

	assert.Equal(t, http.StatusRequestEntityTooLarge, recorder.Code)
}
