# Proving that MadHatter reports to Rustrak

**Date:** 2026-12-20
**Status:** draft — waiting for review
**Issue:** (created alongside this document)

## Intent

The operator runs Rustrak (a self-hosted Sentry clone) and wants certainty that
MadHatter's failures reach it.

## What already works

The reporting path exists and is Sentry-compatible:

- `internal/errreport` wraps `github.com/getsentry/sentry-go v0.50.0`.
- `SENTRY_DSN` turns reporting on; an empty DSN means the SDK is never initialised and
  every capture path is a no-op.
- `SENTRY_ENVIRONMENT` tags the events (default `production`).
- The release is taken from the build identity (`version.Current()`), so an event can be
  tied to the exact binary that produced it.
- `errreport.Middleware` is installed on the API router (`internal/api/server.go:115`):
  it recovers panics, reports 5xx responses nothing else reported, and reports each
  failure exactly once.
- `errreport.Capture` is called by the web layer's error funnel, so an event carries
  the internal error and not just "HTTP 500".
- The README already names Rustrak as a supported target.

## The gap

Nothing proves any of it reaches the tracker:

- The SDK queues asynchronously. A deployment with a wrong DSN, a wrong project id or
  an unreachable tracker produces **no visible symptom** — no error, no log line.
  "The log is clean" is not evidence.
- There is no command an operator can run to ask the tracker "did you get it?".
- The README does not say what a Rustrak DSN looks like, so a misconfigured DSN is
  likely.

The fix is a self-test and the instructions to use it.

## Goals

- One command tells the operator whether the tracker accepts MadHatter's events.
- The command says *why* it failed (unreachable host, rejected project id, wrong
  endpoint), not just "failed".
- The DSN shape for a Rustrak instance is documented.

## Non-goals

- Replacing Sentry, or supporting a second error-reporting protocol.
- Changing what is reported. The scope of the reporting (the request path only) stays
  as it is: a panic in a background worker still takes the process down, which is the
  louder failure.

## Decisions

| Decision | Choice | Why |
|---|---|---|
| How the operator checks | A CLI command | It is the only surface that works when the app is broken, and it is where the operator already goes for migrations, backups and WFH reports. |
| What the command sends | One synthetic event through the SDK's own transport | A hand-rolled HTTP probe would prove the URL works, not that MadHatter's reporting works. |
| How the result is judged | The HTTP status of the ingest request | The SDK's `Transport.SendEvent` returns nothing in v0.50.0, so the status has to be captured underneath it. |
| Which client | A dedicated client, not the global one | The check must not disturb the running app's client, and it needs its own recording transport. |
| The DSN | `SENTRY_DSN`, unchanged | Rustrak speaks the Sentry ingest API, so the same variable serves both. A separate `RUSTRAK_URL` would be a second spelling of one thing. |

## Design

### The check command

`cmd/root.go` gains a command group beside the others (`migrate`, `backup`,
`wfh`):

```go
Errreport struct {
    Check struct{} `cmd:"" help:"Send a self-test event to the configured error tracker and report whether it was accepted"`
} `cmd:"" help:"Error reporting"`
```

`support-rota errreport check`:

1. Reads `SENTRY_DSN`. If it is empty: print "error reporting is off — SENTRY_DSN is not
   set" and exit non-zero. That is a configuration answer, not a failure.
2. Resolves the DSN with `sentry.NewDsn` and prints where the event is going: scheme,
   host, project id, environment and release.
3. Builds a **dedicated** client (`sentry.NewClient`) with the same DSN, environment
   and release as the running app, but with a transport that records the HTTP status of
   the ingest request. `ClientOptions.HTTPTransport` is an `http.RoundTripper`, so the
   recorder is installed underneath the SDK's own HTTP transport — the request the SDK
   builds is the request that goes out.
4. Captures one event ("MadHatter error-reporting self-test") and flushes it with a
   timeout (five seconds).
5. Reports:
   - the tracker answered `2xx` → "the tracker accepted the event" (exit 0);
   - the tracker answered anything else → the status and the body, truncated (exit 1);
   - the request failed → the transport error (DNS, connection refused, TLS) (exit 1);
   - the flush did not drain in time → a timeout (exit 1).

The command must not initialise the global SDK client, and it must not open the
database — it is a network check.

### The self-test helper

New file `internal/errreport/selftest.go`:

```go
// Check sends one self-test event to the tracker at the configured
// DSN and reports whether it was accepted. It never touches the
// global SDK client.
func Check(ctx context.Context, timeout time.Duration) error
```

It returns a typed error carrying the HTTP status and the tracker's response body, so
the CLI can print something useful.

### Documentation

- `README.md`, the error-reporting section: the DSN form for a Rustrak instance (the
  Sentry DSN shape, with the project's public key as the "key" segment), the
  environment tag, and the new command:

  ```
  support-rota errreport check
  ```

- The command's output says what to do when it fails (a `4xx` usually means the
  project id is wrong; a connection error usually means the DSN's host is not reachable
  from the container).

## Tests

- `internal/errreport/selftest_test.go` — an `httptest` server standing in for the
  tracker: a `200` response → `Check` returns nil; a `500` response → `Check` returns
  an error carrying the status; a closed server → `Check` returns a transport error;
  an empty DSN → `Check` returns the "reporting is off" error without touching the
  network.
- `cmd/root_test.go` — the command exits non-zero when reporting is off, and exits zero
  when the fake tracker accepts the event.

## Risks

- **Rustrak versions differ in the ingest endpoint.** The SDK posts envelopes to
  `/api/{project}/envelope/`. A Rustrak old enough to serve only `/api/{project}/store/`
  will reject the event. That is precisely what the check command is for — it turns a
  silent misconfiguration into a visible error — and if the operator's instance turns
  out to be too old, the fix is a transport pointed at the legacy endpoint, which is a
  separate change.
- The self-test event lands in the operator's tracker as a real issue. It should carry
  a recognisable title so it can be dismissed, and the command should say so.
- The check proves the tracker accepts events at the moment it runs. It says nothing
  about events raised later — but the same DSN, transport and release are used, so the
  path is the same one.
