package errreport

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeTracker is a stand-in for a Sentry ingest endpoint. It
// records every envelope posted to it, so a test can assert on
// what the SDK actually sent — not on an internal call count.
type fakeTracker struct {
	server *httptest.Server

	mu        sync.Mutex
	envelopes []string
}

// newFakeTracker starts a fake tracker and returns it with the DSN
// that points the SDK at it.
func newFakeTracker(t *testing.T) (*fakeTracker, string) {
	t.Helper()

	tracker := &fakeTracker{}
	tracker.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		tracker.mu.Lock()
		tracker.envelopes = append(tracker.envelopes, string(body))
		tracker.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(tracker.server.Close)

	dsn := fmt.Sprintf("http://abc123@%s/1", strings.TrimPrefix(tracker.server.URL, "http://"))
	return tracker, dsn
}

// received returns the envelopes the tracker has seen so far.
func (t *fakeTracker) received() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.envelopes...)
}

// initReporting points the SDK at the fake tracker and turns
// reporting on.
func initReporting(t *testing.T, dsn string) {
	t.Helper()
	t.Setenv(envDSN, dsn)
	require.NoError(t, Init())
	t.Cleanup(func() {
		// Leave the global SDK client pointing at a closed server
		// for the next test otherwise.
		t.Setenv(envDSN, "")
		require.NoError(t, Init())
	})
}

// flush waits for the SDK's transport to deliver what it has queued.
func flush(t *testing.T) {
	t.Helper()
	sentry.Flush(2 * time.Second)
}

// TestInit_DisabledWithoutDSN pins the off state: no DSN means no
// error, and reporting stays disabled.
func TestInit_DisabledWithoutDSN(t *testing.T) {
	t.Setenv(envDSN, "")

	require.NoError(t, Init())
	assert.False(t, Enabled(), "reporting must stay off without a DSN")
}

// TestInit_InvalidDSN pins that a malformed DSN is reported as an
// error and leaves reporting off — a typo in the deployment must not
// leave the app in a half-initialized state.
func TestInit_InvalidDSN(t *testing.T) {
	t.Setenv(envDSN, "not-a-dsn")

	err := Init()
	require.Error(t, err, "a malformed DSN must be an error")
	assert.False(t, Enabled(), "a failed init must leave reporting off")
}

// TestMiddleware_PanicIsReportedAndTurnedInto500 pins the headline
// behavior: a panicking handler produces a 500 for the client and
// exactly one event for the tracker.
func TestMiddleware_PanicIsReportedAndTurnedInto500(t *testing.T) {
	tracker, dsn := newFakeTracker(t)
	initReporting(t, dsn)

	handler := Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/dashboard", nil))

	assert.Equal(t, http.StatusInternalServerError, recorder.Code,
		"a panic must become a 500, not a dead connection")
	assert.Contains(t, recorder.Body.String(), "Internal server error.",
		"the panic must not leak its message to the client")

	flush(t)
	envelopes := tracker.received()
	require.Len(t, envelopes, 1, "a panic must produce exactly one event")
	assert.Contains(t, envelopes[0], "boom",
		"the event must carry the panic value")
}

// TestMiddleware_Unreported5xxIsReported pins the fallback: a
// handler that writes a 500 without reporting anything itself still
// produces an event, because the REST API returns its errors
// through huma, which has no hook for this.
func TestMiddleware_Unreported5xxIsReported(t *testing.T) {
	tracker, dsn := newFakeTracker(t)
	initReporting(t, dsn)

	handler := Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/leave", nil))

	assert.Equal(t, http.StatusInternalServerError, recorder.Code)

	flush(t)
	envelopes := tracker.received()
	require.Len(t, envelopes, 1, "an unreported 500 must produce one event")
	assert.Contains(t, envelopes[0], "HTTP 500",
		"the event must say which status failed")
}

// TestMiddleware_NoDuplicateReport pins the one-event rule: a
// handler that reports its own error (the web layer's error funnel
// does) must not be reported again by the status check.
func TestMiddleware_NoDuplicateReport(t *testing.T) {
	tracker, dsn := newFakeTracker(t)
	initReporting(t, dsn)

	handler := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Capture(r.Context(), errors.New("database is locked"))
		w.WriteHeader(http.StatusInternalServerError)
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/team", nil))

	assert.Equal(t, http.StatusInternalServerError, recorder.Code)

	flush(t)
	envelopes := tracker.received()
	require.Len(t, envelopes, 1, "a failure must produce exactly one event")
	assert.Contains(t, envelopes[0], "database is locked",
		"the event must carry the real cause, not the bare status")
	assert.NotContains(t, envelopes[0], "HTTP 500",
		"the status check must not add a second event")
}

// TestMiddleware_SuccessIsNotReported pins that a healthy request
// produces no events at all.
func TestMiddleware_SuccessIsNotReported(t *testing.T) {
	tracker, dsn := newFakeTracker(t)
	initReporting(t, dsn)

	handler := Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))

	assert.Equal(t, http.StatusOK, recorder.Code)

	flush(t)
	assert.Empty(t, tracker.received(), "a successful request must not be reported")
}

// TestMiddleware_DisabledReportingIsInert pins that with reporting
// off the middleware still does its other job — turning a panic
// into a 500 — but sends nothing anywhere.
func TestMiddleware_DisabledReportingIsInert(t *testing.T) {
	t.Setenv(envDSN, "")
	require.NoError(t, Init())

	handler := Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/dashboard", nil))

	assert.Equal(t, http.StatusInternalServerError, recorder.Code,
		"the panic must still become a 500 with reporting off")
}

// TestCapture_NilErrorIsIgnored pins that a nil error is never
// reported — the web layer's error funnel passes a nil error for
// some responses.
func TestCapture_NilErrorIsIgnored(t *testing.T) {
	tracker, dsn := newFakeTracker(t)
	initReporting(t, dsn)

	Capture(t.Context(), nil)

	flush(t)
	assert.Empty(t, tracker.received(), "a nil error must not be reported")
}

// requestHeaders pulls the request headers out of an envelope. An
// envelope is a header line, an item header line and then the item's
// JSON payload, so the payload is the third line.
func requestHeaders(t *testing.T, envelope string) map[string]any {
	t.Helper()

	lines := strings.Split(envelope, "\n")
	require.GreaterOrEqual(t, len(lines), 3, "the envelope must carry a payload")

	var event struct {
		Request struct {
			Headers map[string]any `json:"headers"`
		} `json:"request"`
	}
	require.NoError(t, json.Unmarshal([]byte(lines[2]), &event))

	return event.Request.Headers
}

// TestMiddleware_AuthorizationHeaderIsNotReported pins that the
// REST API's bearer token never reaches the tracker. sentry-go
// strips the Cookie header but keeps Authorization, so the
// middleware has to remove it itself.
func TestMiddleware_AuthorizationHeaderIsNotReported(t *testing.T) {
	tracker, dsn := newFakeTracker(t)
	initReporting(t, dsn)

	handler := Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))

	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/leave", nil)
	request.Header.Set("Authorization", "Bearer super-secret-api-token")
	request.Header.Set("X-Real-Header", "keep-me")

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	flush(t)
	envelopes := tracker.received()
	require.Len(t, envelopes, 1, "the failure must still be reported")
	assert.NotContains(t, envelopes[0], "super-secret-api-token",
		"the bearer token must not be in the event")

	headers := requestHeaders(t, envelopes[0])
	assert.NotContains(t, headers, "Authorization",
		"the Authorization header must not be in the event")
	assert.Contains(t, headers, "X-Real-Header",
		"the headers that are not credentials must still be there")
}

// TestMiddleware_CookieHeaderIsNotReported pins that the web UI's
// session cookie does not reach the tracker either.
func TestMiddleware_CookieHeaderIsNotReported(t *testing.T) {
	tracker, dsn := newFakeTracker(t)
	initReporting(t, dsn)

	handler := Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))

	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/team", nil)
	request.AddCookie(&http.Cookie{
		Name:     "session_token",
		Value:    "super-secret-session",
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	flush(t)
	envelopes := tracker.received()
	require.Len(t, envelopes, 1, "the failure must still be reported")
	assert.NotContains(t, envelopes[0], "super-secret-session",
		"the session cookie must not be in the event")

	headers := requestHeaders(t, envelopes[0])
	assert.NotContains(t, headers, "Cookie",
		"the Cookie header must not be in the event")
}
