# Every relevant error reaches the tracker

**Date:** 2026-12-20
**Status:** draft — waiting for review
**Issue:** (created alongside this document)

## Intent

The operator runs Rustrak (a self-hosted Sentry clone) as MadHatter's error tracker.
Events already arrive — the backend request path is covered. What is missing is
everything else: the background workers' failures, and the errors that happen in the
browser.

## What already works

- `errreport.Middleware` is the outermost middleware on the server's chi router
  (`internal/api/server.go:115`), and the **web UI is mounted below it**
  (`internal/api/web_routes.go`: `s.router.Mount("/", webHandler.Router())`). There is
  one server (`api.NewServer`), so every web page and every API call is inside the
  middleware: a panic anywhere below it is recovered, reported, and turned into a 500.
- The web error funnel (`internal/web/http_error.go:45`) reports the internal cause of
  a 5xx, and the middleware's status check sees the flag and does not report the same
  failure twice.
- The leave-proposal handlers report their own errors.
- `errreport.Capture` falls back to `sentry.CurrentHub()` when the context carries no
  request hub, so it works from a background goroutine.

The request path needs nothing.

## The gaps

### 1. The background workers

Five failures reach the log and nothing else:

| Where | What fails | Why the operator cares |
|---|---|---|
| `internal/holiday/scheduler.go:193` | the holiday feed fetch | without the feed the rota hands out duty on Christmas Eve |
| `internal/wfh/scheduler.go:89` | the WFH settlement | the quota decisions do not happen |
| `internal/wfh/scheduler.go:97` | the WFH past-period purge | the table grows without bound |
| `internal/auth/session.go:159` | the session cleanup | expired sessions pile up |
| `internal/notify/outbox_worker.go:251` | a notification exhausted its attempts | that notification will **never** be delivered |

A panic in a worker takes the process down. The crash is loud — the orchestrator
restarts the container — but the tracker never sees it. A crash-looping container is
the most relevant error of all, and it is invisible in Rustrak.

### 2. The browser

Nothing. There is no `window.onerror` hook, no `unhandledrejection` hook and no HTMX
error listener. A JavaScript error on the dashboard is invisible: the page quietly
stops working, and nobody knows.

## Decisions

| Decision | Choice | Why |
|---|---|---|
| The workers' failures | `errreport.Capture(ctx, err)` beside each `slog.Error` | One line per site; the error already exists and is already logged. |
| A worker's panic | Report it, then re-panic | The crash stays the loud failure it is today — a silently stopped worker is the worse failure — but the tracker also sees it. |
| The intermediate notification retries | Not reported | Every failed attempt is retried with a backoff; reporting each one would flood the tracker. The **dead** transition is the event. |
| Where the browser hook lives | A vendored script under `/static/js/`, loaded by the base template | The CSP is `script-src 'self'`, so a same-origin script is allowed with no policy change. |
| What the browser sends | message, kind, stack, source file, line, column, page URL | Enough to locate the failure; nothing else. |
| The endpoint | `POST /errreport` on the web router, public | An error on the login page happens before there is a session. |
| The endpoint's guards | A per-IP rate limit, an 8 KB body cap, a field whitelist | A public relay to the tracker is an abuse vector. The repo already has the rate limiter (`internal/ratelimit`, used by the OAuth callback and the calendar feeds) and the `ClientKeyFromRequest` key. |
| CSRF | The endpoint is exempt, like `/unsubscribe` | A `sendBeacon` POST carries no token and no form field. The endpoint mutates nothing and forges no session — the same argument the unsubscribe exemption makes. The exemption becomes a small set rather than the single `csrfExemptPath` constant. |
| The tracker event | One event per browser error, tagged `source=frontend` | So the operator can tell browser errors from server errors at a glance. |
| The signed-in user | The user id is attached when there is a session | Triage: which colleague hit the error. The name is not attached. |
| Cookies, headers, form values | Never forwarded | The payload is a whitelist, so there is nothing to scrub. The SDK's own cookie scrubbing does not apply to fields we build by hand. |
| The self-test command | Dropped | The operator's evidence is that events already arrive, so the plumbing is proven. A command that re-proves it is work nobody asked for. The browser path is verified with a one-line console throw, which the README documents. |

## Design

### The backend

`internal/errreport/errreport.go` gains one helper:

```go
// ReportPanic reports a panic and re-panics, so a worker still takes
// the process down — the crash is the louder failure — but the tracker
// also sees it. Use it as the first defer in a worker goroutine.
func ReportPanic(ctx context.Context) {
    if r := recover(); r != nil {
        Capture(ctx, fmt.Errorf("panic: %v\n%s", r, debug.Stack()))
        panic(r)
    }
}
```

The five worker sites get `errreport.Capture(ctx, err)` next to their existing
`slog.Error`, and the worker goroutines get `defer errreport.ReportPanic(ctx)`:

- `internal/holiday/scheduler.go` — the scheduler loop and the fetch error;
- `internal/wfh/scheduler.go` — the settlement loop, the settlement error and the
  purge error;
- `internal/auth/session.go` — the session cleanup goroutine;
- `internal/notify/outbox_worker.go` — the worker loop and the dead-row transition;
- `internal/api/server.go` — the leave cleanup goroutine and the notification worker.

The events carry no request scope (there is no request), so the error message is the
whole event. That is enough: each site already knows what it was doing.

### The browser

**The script** — new `internal/web/assets/js/error-reporting.js`, loaded by the base
template next to the other scripts:

```js
// Reports browser errors to the server, which forwards them to the
// error tracker. Nothing here may throw: a broken reporter must not
// break the page it is reporting on.
(function () {
  if (window.__madhatterErrorReporting) return;
  window.__madhatterErrorReporting = true;

  function report(payload) {
    try {
      var body = JSON.stringify(payload);
      if (navigator.sendBeacon) {
        navigator.sendBeacon('/errreport', new Blob([body], { type: 'application/json' }));
      } else {
        fetch('/errreport', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: body,
          keepalive: true
        });
      }
    } catch (e) {
      /* never let reporting break the page */
    }
  }

  function where(event) {
    return {
      message: event.message || String(event.error || ''),
      source: event.filename || '',
      line: event.lineno || 0,
      column: event.colno || 0,
      stack: (event.error && event.error.stack) || '',
      url: window.location.href
    };
  }

  window.addEventListener('error', function (event) {
    report(Object.assign({ kind: 'error' }, where(event)));
  });

  window.addEventListener('unhandledrejection', function (event) {
    var reason = event.reason || {};
    report({
      kind: 'unhandledrejection',
      message: reason.message || String(event.reason || ''),
      stack: reason.stack || '',
      url: window.location.href
    });
  });

  // HTMX reports its own failures as events: a request that never
  // arrived (sendError), a response the server refused (responseError),
  // and a request that timed out.
  document.body.addEventListener('htmx:sendError', function (event) {
    report({ kind: 'htmx:sendError', message: 'The request did not reach the server.', url: window.location.href });
  });
  document.body.addEventListener('htmx:responseError', function (event) {
    report({ kind: 'htmx:responseError', message: 'The server refused the request.', url: window.location.href });
  });
  document.body.addEventListener('htmx:timeout', function (event) {
    report({ kind: 'htmx:timeout', message: 'The request timed out.', url: window.location.href });
  });
})();
```

`sendBeacon` is used first because it survives the page going away — an error during
unload is exactly the kind that is easiest to lose. The blob's content type is
`application/json`, which is what the endpoint parses.

**The endpoint** — new `internal/web/error_handlers.go`:

- `POST /errreport`, registered on the web router outside the authenticated groups.
- The body is read through `http.MaxBytesReader` with an 8 KB cap; a larger body is
  refused with 413.
- The body is parsed as JSON into a small struct with only the whitelisted fields.
  Anything else in the payload is ignored — it is never forwarded.
- The request is rate limited per client IP with the repo's `ratelimit` package (the
  same wiring as the OAuth callback and the calendar feeds).
- The event is forwarded with a new exported helper in `internal/errreport`:

  ```go
  // CaptureBrowserError forwards a browser error to the tracker. The
  // payload is a whitelist: nothing the browser sends beyond these
  // fields is forwarded.
  func CaptureBrowserError(ctx context.Context, payload BrowserError) error
  ```

  which sets a scope with the tags `source=frontend` and the page URL, and attaches
  the user id when the request carries a session.
- The handler answers **202 Accepted** — the event is queued, the browser does not
  wait for the tracker.
- The CSRF exemption grows from the single `csrfExemptPath` constant to a small set
  that also contains `/errreport`.

### What the operator sees

In Rustrak, a browser error looks like:

```
TypeError: Cannot read properties of undefined (reading 'id')
  source=frontend  url=/dashboard  user=<id>
```

and a worker failure like:

```
WFH settlement error: database is locked
```

## Tests

Backend:

- `internal/errreport`: `ReportPanic` reports the panic and re-panics (the test
  recovers the re-panic and asserts the event was captured);
- the five worker sites: each reports — the tests assert an event reaches the fake
  tracker when the worker fails;
- the notification worker reports the dead transition and **not** an intermediate
  retry.

Browser:

- `internal/web/error_handlers_test.go`: the endpoint accepts a well-formed payload
  and forwards one event with the `source=frontend` tag; a payload with extra fields
  forwards only the whitelisted ones; a body over the cap is refused with 413; a
  request over the rate limit is refused with 429; a request with no session still
  produces an event (without a user id); the endpoint is exempt from CSRF;
- the script is present in the base template and the CSP still allows it.

## Documentation

- `README.md`, the error-reporting section: what is reported — the request path (web
  and API), the background workers, and the browser — and how to verify the browser
  path with a one-line console throw.
- No new environment variable, and no new CLI command, so `CONSOLIDATED_REFERENCE.md`
  and the help page need no change.

## Risks

- **The endpoint is public.** Anyone who can reach the server can make it write events
  to the tracker. The rate limit, the size cap and the whitelist bound the damage; the
  tracker's own rate limits bound the rest. A signed token (like the calendar feed's)
  would close it further, at the cost of a token in every page.
- **A browser error storm** (a script that throws on every page load) could flood the
  tracker. The per-IP rate limit bounds it.
- The browser events carry no stack from the server side and no user agent unless it
  is added to the whitelist; the tracker shows the browser's own user agent from the
  event it sends, but not ours.
