// Package errreport reports runtime failures to a Sentry-compatible
// error tracker — Sentry itself, or a self-hosted Rustrak instance
// (Rustrak speaks the Sentry ingest API, so the same DSN and the
// same SDK work against both).
//
// Reporting is off unless SENTRY_DSN is set. With an empty DSN the
// Sentry client is never initialized and every function here is a
// no-op, so a deployment that never heard of Sentry behaves exactly
// as it did before: no network calls, no goroutines, no allocations
// beyond a context value.
//
// The request path is covered by the middleware below: a panic
// anywhere under it is recovered, reported, and turned into a 500.
//
// The background workers — the WFH settlement scheduler, the holiday
// fetcher, the session and leave cleanup tasks, the notification
// worker — have no request to hang a scope on, so they report their
// failures with Capture next to the log line they already write. A
// panic in a worker still takes the process down, the orchestrator
// restarts the container, and the failure is loud: recovering it
// would instead leave the worker silently stopped, which is a worse
// failure than the crash it replaces. ReportPanic reports the panic
// and re-raises it, so the tracker sees the crash too.
package errreport

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"runtime/debug"
	"strings"
	"sync/atomic"

	"github.com/getsentry/sentry-go"
	"github.com/inful/madhatter/internal/version"
)

const (
	// envDSN is the Sentry DSN. It is the project identifier, not a
	// credential — Sentry treats it as public — but it is still read
	// from the environment so the same binary can report to a
	// different tracker per deployment.
	envDSN = "SENTRY_DSN"
	// envEnvironment names the environment the events are tagged
	// with, so a staging instance and the production one can be
	// told apart in the tracker.
	envEnvironment = "SENTRY_ENVIRONMENT"
	// defaultEnvironment is used when envEnvironment is unset.
	defaultEnvironment = "production"
)

// enabled records whether reporting is on. It is the single gate
// every capture path checks, so a deployment without a DSN never
// reaches the SDK at all.
var enabled atomic.Bool

// flagKey is the context key for the per-request report flag.
type flagKey struct{}

// reportFlag records whether the current request has already been
// reported. It is shared by pointer through the request context so
// the handler that reports its own error and the middleware that
// checks the response status agree on a single event per failure.
//
// It is atomic because a background worker can capture with the
// request's context — the manual holiday refresh runs after the
// request that asked for it has returned — and the middleware reads
// the flag in the request's own goroutine.
type reportFlag struct {
	reported atomic.Bool
}

// Init initializes error reporting from the environment.
//
//	SENTRY_DSN         the tracker DSN; empty leaves reporting off
//	SENTRY_ENVIRONMENT environment tag; defaults to "production"
//
// The release is taken from the build identity (the same string the
// page footer shows), so an event can be tied to the exact binary
// that produced it.
//
// An empty DSN is not an error: it means reporting is off.
func Init() error {
	dsn := os.Getenv(envDSN)
	if dsn == "" {
		enabled.Store(false)
		slog.Info("error reporting disabled", "reason", envDSN+" is not set")
		return nil
	}

	environment := os.Getenv(envEnvironment)
	if environment == "" {
		environment = defaultEnvironment
	}

	err := sentry.Init(sentry.ClientOptions{
		Dsn:         dsn,
		Environment: environment,
		Release:     version.Current(),
		// Every captured error carries the stack of the call site
		// that produced it, so an issue can be traced to a line.
		AttachStacktrace: true,
	})
	if err != nil {
		enabled.Store(false)
		return fmt.Errorf("initialize error reporting: %w", err)
	}

	enabled.Store(true)
	slog.Info("error reporting enabled", "environment", environment, "release", version.Current())
	return nil
}

// Enabled reports whether error reporting is active. When it is
// not, Capture and the middleware do nothing.
func Enabled() bool {
	return enabled.Load()
}

// Diagnosable is implemented by a panic value that carries a message
// which is safe to send to the client.
//
// The recovery in Middleware answers with that message instead of the
// generic "Internal server error.", so a failure that is a
// programming error — a route that lost its middleware, say — is
// diagnosable from the response and not only from the log. A panic
// that does not implement it keeps the generic message: the panic
// value may hold anything, and it is not shown to clients.
type Diagnosable interface {
	error
	// PublicMessage returns the message to send to the client.
	PublicMessage() string
}

// Middleware wires error reporting into every HTTP request. It:
//
//   - puts a request scope on the request context, so an event
//     carries the URL, method and headers of the request that failed
//   - recovers panics, reports them, and turns them into a 500
//     instead of letting the connection die mid-response
//   - reports 5xx responses that nothing reported itself (the REST
//     API returns its errors through huma, which has no hook for
//     this)
//
// Exactly one event is produced per failure: Capture sets the flag
// on the request context, so a handler that reported its own error
// is not reported a second time by the status check below.
func Middleware(next http.Handler) http.Handler {
	//nolint:contextcheck // The handler signature is fixed by net/http, so the closure cannot take a context parameter. The context it works with is r.Context() and is passed down explicitly.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flag := &reportFlag{}
		r = r.WithContext(context.WithValue(r.Context(), flagKey{}, flag))

		// The hub carries the scope the event is built from. One is
		// cloned per request so concurrent requests cannot see each
		// other's scope.
		hub := sentry.GetHubFromContext(r.Context())
		if hub == nil {
			hub = sentry.CurrentHub().Clone()
			r = r.WithContext(sentry.SetHubOnContext(r.Context(), hub))
		}
		hub.Scope().SetRequest(scrubCredentials(r))

		ctx := r.Context()
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		defer func(ctx context.Context) {
			if recovered := recover(); recovered != nil {
				err := fmt.Errorf("panic: %v", recovered)
				slog.ErrorContext(ctx, "panic recovered",
					"panic", recovered, "stack", string(debug.Stack()))
				report(ctx, err, flag)
				http.Error(recorder, publicPanicMessage(recovered), http.StatusInternalServerError)
				return
			}
			if recorder.status >= http.StatusInternalServerError && !flag.reported.Load() {
				report(ctx, fmt.Errorf("HTTP %d response", recorder.status), flag)
			}
		}(ctx)

		next.ServeHTTP(recorder, r)
	})
}

// publicPanicMessage returns the message the recovery sends to the
// client. A panic that implements Diagnosable names its own message —
// a mis-wired route then says so instead of showing a bare 500.
// Anything else gets the generic message, because the panic value may
// hold data the client must not see.
func publicPanicMessage(recovered any) string {
	if d, ok := recovered.(Diagnosable); ok {
		if msg := d.PublicMessage(); msg != "" {
			return msg
		}
	}
	return "Internal server error."
}

// Capture reports err to the error tracker, using the request scope
// on ctx when the context carries one. It is the call sites' way of
// reporting a failure they already know about — the web layer's
// error funnel uses it so the event carries the internal error, not
// just "HTTP 500".
//
// Capture is a no-op when reporting is off or when err is nil.
func Capture(ctx context.Context, err error) {
	if err == nil || !Enabled() {
		return
	}
	flag, _ := ctx.Value(flagKey{}).(*reportFlag)
	report(ctx, err, flag)
}

// SkipReport marks the request's response as an expected failure, so
// the middleware does not report it.
//
// A readiness probe that answers 503 because the database is
// unreachable is the probe working, not an incident. Without this, the
// tracker would get one event per probe tick — thirty a minute — for
// as long as the database was down, and the failures that matter
// would be buried under them.
//
// The exemption covers the status check only. A panic is still
// reported: it is a bug, not an expected answer.
func SkipReport(ctx context.Context) {
	flag, _ := ctx.Value(flagKey{}).(*reportFlag)
	if flag != nil {
		flag.reported.Store(true)
	}
}

// ReportPanic reports a panic and re-panics, so a worker still takes
// the process down — the crash is the louder failure — but the tracker
// also sees it. Use it as the first defer in a worker goroutine.
//
// The context carries no request scope (a background goroutine has no
// request), so the capture falls back to the current hub.
func ReportPanic(ctx context.Context) {
	if r := recover(); r != nil {
		Capture(ctx, fmt.Errorf("panic: %v\n%s", r, debug.Stack()))
		panic(r)
	}
}

// report sends err to the tracker and marks the request as reported.
// It is the single place that talks to the SDK.
func report(ctx context.Context, err error, flag *reportFlag) {
	if flag != nil {
		flag.reported.Store(true)
	}
	if !Enabled() {
		return
	}

	hub := sentry.GetHubFromContext(ctx)
	if hub == nil {
		hub = sentry.CurrentHub()
	}
	if hub == nil {
		return
	}

	hub.CaptureException(err)
}

// sensitiveQueryParams are the query parameters whose value is a
// credential.
//
// "token" is the calendar subscription token and the one-click
// unsubscribe token. "code" is the OAuth authorization code: it is
// exchanged for a token, so it is a credential while it is unredeemed.
// "state" is the OAuth CSRF token.
//
// The OAuth callback carries the last two: its URL is
// /auth/callback?code=...&state=...&provider=..., and a failed
// exchange answers 502, which the middleware above reports — so the
// code and the state used to reach the tracker on every failed
// sign-in.
var sensitiveQueryParams = []string{"token", "code", "state"}

// scrubCredentials returns the request as the event should carry
// it: without the credentials the SDK does not strip itself.
//
// sentry-go always drops the Cookie header and, with the default
// data-collection settings, does not collect cookies at all — so the
// web UI's session cookie never leaves the app. It does NOT drop
// Authorization: the REST API authenticates with "Authorization:
// Bearer <token>", and that token would be stored verbatim in every
// event for a failed API call. A tracker is a place a credential
// should not sit in, so the header is removed here.
//
// The URL is scrubbed too. The calendar feed carries the
// subscription token in its path and the unsubscribe link carries it
// in its query string, so a 500 or a panic on either path copied a
// live credential into the tracker — a third-party system the app
// cannot audit or delete from.
//
// The request is only copied when it actually carries something to
// scrub, so the common (cookie-authenticated web) request pays
// nothing.
func scrubCredentials(r *http.Request) *http.Request {
	hasAuth := r.Header.Get("Authorization") != "" || r.Header.Get("Proxy-Authorization") != ""
	if !hasAuth && !hasCredentialInURL(r) {
		return r
	}
	scrubbed := r.Clone(r.Context())
	scrubbed.Header.Del("Authorization")
	scrubbed.Header.Del("Proxy-Authorization")
	scrubbed.URL.Path = scrubTokenInPath(scrubbed.URL.Path)
	scrubbed.URL.RawQuery = scrubSensitiveQueryParams(scrubbed.URL.RawQuery)
	return scrubbed
}

// calendarPathSegment is the path prefix whose next segment is a
// calendar subscription token.
const calendarPathSegment = "/calendar/"

// hasCredentialInURL reports whether the request carries a token in
// its path or a credential in its query string.
func hasCredentialInURL(r *http.Request) bool {
	if r.URL == nil {
		return false
	}
	if strings.Contains(r.URL.Path, calendarPathSegment) {
		return true
	}
	for _, name := range sensitiveQueryParams {
		if strings.Contains(r.URL.RawQuery, name+"=") {
			return true
		}
	}
	return false
}

// scrubTokenInPath replaces the subscription token in a calendar feed
// path with a placeholder.
func scrubTokenInPath(path string) string {
	idx := strings.Index(path, calendarPathSegment)
	if idx < 0 {
		return path
	}
	rest := path[idx+len(calendarPathSegment):]
	slash := strings.Index(rest, "/")
	if slash < 0 {
		return path[:idx+len(calendarPathSegment)] + "redacted"
	}
	return path[:idx+len(calendarPathSegment)] + "redacted" + rest[slash:]
}

// scrubSensitiveQueryParams removes the credential parameters from a
// query string.
//
// The names are the ones in sensitiveQueryParams: the subscription
// and unsubscribe tokens, the OAuth authorization code and the OAuth
// CSRF state. A parameter whose name merely ends with one of them
// ("zipcode") is not touched — the removal is by exact name.
func scrubSensitiveQueryParams(raw string) string {
	if raw == "" {
		return raw
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return raw
	}
	scrubbed := false
	for _, name := range sensitiveQueryParams {
		if _, present := values[name]; present {
			values.Del(name)
			scrubbed = true
		}
	}
	if !scrubbed {
		return raw
	}
	return values.Encode()
}

// statusRecorder remembers the status code the handler wrote, so
// the middleware can tell a 500 from a 200 after the fact.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

// WriteHeader records the status code before passing it on.
func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Write records an implicit 200 and passes the body on.
func (s *statusRecorder) Write(b []byte) (int, error) {
	return s.ResponseWriter.Write(b)
}

// Flush keeps the http.Flusher contract for handlers that stream.
func (s *statusRecorder) Flush() {
	if flusher, ok := s.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}
