# The health and readiness endpoints

**Date:** 2026-12-31
**Status:** approved — "just endpoints", no manifest
**Issue:** (created alongside this document)

## Intent

The app is deployed in Kubernetes and the orchestrator needs two probe endpoints: one that
says the process is alive and one that says the app can serve traffic. Neither exists
today.

## Goals

- `GET /healthz` — the liveness probe.
- `GET /readyz` — the readiness probe.
- Both answer without a session, without a token and without a CSRF token: the probes are
  the one caller that has no credentials.
- No new dependency, no new configuration, no new port.

## Non-goals

- **A Kubernetes manifest.** The operator asked for the endpoints only. The probe
  configuration is documented in the README's Deployment section instead.
- **A separate probe port.** The probes reach the pod directly, not through the ingress,
  and the deployment is a single replica (SQLite takes one write lock, and the running
  server holds it), so one listener is enough.
- **A "draining" state.** The graceful shutdown closes the listener before it drains, so
  the probe already fails with connection refused once SIGTERM arrives. The
  endpoint-propagation race on a rolling update belongs in the manifest's `preStop` hook.
- **Registering them through HUMA.** They would land in the OpenAPI document, which is the
  wrong place for an operator endpoint. The house already has plain chi routes for exactly
  this kind of thing: `/unsubscribe` and the calendar feeds.

## Decisions

| Decision | Choice | Why |
|---|---|---|
| The two probes | `/healthz` (liveness) and `/readyz` (readiness) | The names Kubernetes documents. |
| What liveness checks | Nothing — the process answered | A broken database is not fixed by restarting the pod: the database is a file on a volume. A liveness probe that failed on it would turn a bad afternoon into a restart loop. |
| What readiness checks | The database answers | The database is the app's only real dependency. Everything else — the holiday feed, the mail server — is optional and already degrades to a warning. |
| How it checks | A new `database.DB.Ping(ctx)`, three lines, wrapping the `PingContext` the open path already uses | The schema is not checked: the server migrates before it starts listening, so a server that answers is a server with the schema it was built for. |
| Where the routes live | The app's own chi router (`internal/api`), registered above the web UI's mount | The probes describe the server, not the web UI. The API server owns the database handle and the lifecycle. |
| The failure body | `not ready`, with the reason in the log | The endpoint is public — it sits on the same port as the web UI — and an internal error string can carry the path of the database file. The house does not leak internals to clients. |
| The tracker | A failing readiness probe is not reported | `errreport.Middleware` reports every 5xx. A 503 from `/readyz` would land in the tracker once per probe tick — thirty a minute — for as long as the database is unreachable, burying the failures that matter. The exemption is one exported function in `errreport`. |
| The bodies | Plain text | The orchestrator reads the status code; a human running `curl` reads the line. |

## Design

**`internal/database/db.go`** — the readiness probe's question:

```go
// Ping checks that the database is reachable.
func (db *DB) Ping(ctx context.Context) error {
	return db.db.PingContext(ctx)
}
```

**`internal/errreport/errreport.go`** — the exemption:

```go
// SkipReport marks the request's response as an expected failure, so
// the middleware does not report it.
func SkipReport(ctx context.Context) { ... }
```

**`internal/api/health.go`** (new) — the two handlers, the registration and the shared
writer for the probe's answer.

## Tests

- `internal/database/db_test.go` — the ping answers on a live database and fails on a
  closed one.
- `internal/errreport/errreport_test.go` — a 5xx is reported without the exemption and is
  not reported with it, in the same test, against the same tracker.
- `internal/api/health_test.go` — both endpoints answer without a session; a closed
  database takes `/readyz` down and leaves `/healthz` alone; the failing probe produces
  no tracker event.

## Documentation

- `README.md` — a `### Kubernetes` section under Deployment, with the probe configuration.
- `CONSOLIDATED_REFERENCE.md` — the two endpoints in the API reference.

## Risks

- **The probes are public.** They sit on the same port as the web UI, so anything that can
  reach the app can read them. They say "ok" and "ready" and nothing else.
- **A readiness probe that only checks the database is a shallow check.** A corrupt
  database file passes the ping and fails every page. Catching that means running
  `PRAGMA integrity_check`, which is far too expensive for a probe that runs every few
  seconds.
- **The single-writer rule still applies.** The probes do not change it: two pods on one
  database file cannot both serve the rota.
