package errreport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
	tracker, dsn := testutil.NewFakeTracker(t)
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

	tracker.Flush()
	envelopes := tracker.Received()
	require.Len(t, envelopes, 1, "a panic must produce exactly one event")
	assert.Contains(t, envelopes[0], "boom",
		"the event must carry the panic value")
}

// TestMiddleware_Unreported5xxIsReported pins the fallback: a
// handler that writes a 500 without reporting anything itself still
// produces an event, because the REST API returns its errors
// through huma, which has no hook for this.
func TestMiddleware_Unreported5xxIsReported(t *testing.T) {
	tracker, dsn := testutil.NewFakeTracker(t)
	initReporting(t, dsn)

	handler := Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/leave", nil))

	assert.Equal(t, http.StatusInternalServerError, recorder.Code)

	tracker.Flush()
	envelopes := tracker.Received()
	require.Len(t, envelopes, 1, "an unreported 500 must produce one event")
	assert.Contains(t, envelopes[0], "HTTP 500",
		"the event must say which status failed")
}

// TestMiddleware_NoDuplicateReport pins the one-event rule: a
// handler that reports its own error (the web layer's error funnel
// does) must not be reported again by the status check.
func TestMiddleware_NoDuplicateReport(t *testing.T) {
	tracker, dsn := testutil.NewFakeTracker(t)
	initReporting(t, dsn)

	handler := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Capture(r.Context(), errors.New("database is locked"))
		w.WriteHeader(http.StatusInternalServerError)
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/team", nil))

	assert.Equal(t, http.StatusInternalServerError, recorder.Code)

	tracker.Flush()
	envelopes := tracker.Received()
	require.Len(t, envelopes, 1, "a failure must produce exactly one event")
	assert.Contains(t, envelopes[0], "database is locked",
		"the event must carry the real cause, not the bare status")
	assert.NotContains(t, envelopes[0], "HTTP 500",
		"the status check must not add a second event")
}

// TestMiddleware_SuccessIsNotReported pins that a healthy request
// produces no events at all.
func TestMiddleware_SuccessIsNotReported(t *testing.T) {
	tracker, dsn := testutil.NewFakeTracker(t)
	initReporting(t, dsn)

	handler := Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))

	assert.Equal(t, http.StatusOK, recorder.Code)

	tracker.Flush()
	assert.Empty(t, tracker.Received(), "a successful request must not be reported")
}

// TestMiddleware_SkipReport_KeepsAnExpectedFailureOutOfTheTracker
// pins the exemption, in both directions against the same tracker: a
// 5xx is reported when nothing asked otherwise, and the same 5xx is
// silent when the handler marked it as expected.
//
// The readiness probe is the caller: it answers 503 while the
// database is unreachable, and one event per probe tick would bury
// the failures that matter.
func TestMiddleware_SkipReport_KeepsAnExpectedFailureOutOfTheTracker(t *testing.T) {
	tracker, dsn := testutil.NewFakeTracker(t)
	initReporting(t, dsn)

	plain := Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))

	recorder := httptest.NewRecorder()
	plain.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", nil))

	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	tracker.Flush()
	require.NotEmpty(t, tracker.Received(), "a 5xx must be reported without the exemption")

	marked := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		SkipReport(r.Context())
		w.WriteHeader(http.StatusServiceUnavailable)
	}))

	recorder = httptest.NewRecorder()
	marked.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", nil))

	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	tracker.Flush()
	assert.Len(t, tracker.Received(), 1, "an expected failure must not be reported")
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
	tracker, dsn := testutil.NewFakeTracker(t)
	initReporting(t, dsn)

	Capture(t.Context(), nil)

	tracker.Flush()
	assert.Empty(t, tracker.Received(), "a nil error must not be reported")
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
	tracker, dsn := testutil.NewFakeTracker(t)
	initReporting(t, dsn)

	handler := Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))

	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/leave", nil)
	request.Header.Set("Authorization", "Bearer super-secret-api-token")
	request.Header.Set("X-Real-Header", "keep-me")

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	tracker.Flush()
	envelopes := tracker.Received()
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
	tracker, dsn := testutil.NewFakeTracker(t)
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

	tracker.Flush()
	envelopes := tracker.Received()
	require.Len(t, envelopes, 1, "the failure must still be reported")
	assert.NotContains(t, envelopes[0], "super-secret-session",
		"the session cookie must not be in the event")

	headers := requestHeaders(t, envelopes[0])
	assert.NotContains(t, headers, "Cookie",
		"the Cookie header must not be in the event")
}

// TestCapture_FromBackgroundGoroutine pins that a worker that
// captures with the request's context — the manual holiday refresh
// runs after the request that asked for it has returned — reports
// its failure and keeps the one-event-per-failure rule.
func TestCapture_FromBackgroundGoroutine(t *testing.T) {
	tracker, dsn := testutil.NewFakeTracker(t)
	initReporting(t, dsn)

	done := make(chan struct{})
	handler := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		go func(ctx context.Context) {
			defer close(done)
			Capture(ctx, errors.New("worker failure"))
		}(ctx)
		<-done
		w.WriteHeader(http.StatusInternalServerError)
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/team", nil))

	tracker.Flush()
	envelopes := tracker.Received()
	require.Len(t, envelopes, 1, "a failure must produce exactly one event")
	assert.Contains(t, envelopes[0], "worker failure",
		"the event must carry the worker's failure")
}

// TestReportPanic_ReportsAndRepanics pins the worker's panic
// contract: the tracker sees the panic, and the panic still takes the
// process down. A worker that stopped silently would be the worse
// failure, so the panic is re-raised after the report.
//
// The context carries no request scope — a background goroutine has no
// request — so the capture falls back to the current hub.
func TestReportPanic_ReportsAndRepanics(t *testing.T) {
	tracker, dsn := testutil.NewFakeTracker(t)
	initReporting(t, dsn)

	func() {
		// The recover-defer is registered first, so it runs last: it
		// catches the panic that ReportPanic re-raises.
		defer func() {
			recovered := recover()
			require.NotNil(t, recovered, "the panic must be re-raised")
			assert.Equal(t, "boom", recovered, "the original panic value must survive")
		}()
		defer ReportPanic(t.Context())
		panic("boom")
	}()

	tracker.Flush()
	envelopes := tracker.Received()
	require.Len(t, envelopes, 1, "the panic must produce exactly one event")
	assert.Contains(t, envelopes[0], "panic: boom",
		"the event must carry the panic value")
	assert.Contains(t, envelopes[0], "goroutine",
		"the event must carry the stack of the panic")
}
