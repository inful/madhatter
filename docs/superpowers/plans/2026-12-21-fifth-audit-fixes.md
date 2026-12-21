# Fifth Audit Fixes — Implementation Plan

**Goal:** Fix the findings of the fifth full-repository audit of `madhatter` (v0.53.2).

**Status:** Shipped. The findings below are listed with the fix and the test that pins it.

**Architecture:** One branch (`fix/audit-2026`), one PR. The work split by area, not by
person, because the areas share files: the database layer, the WFH service, the rota
engine, the API surface, the auth surface and the web surface all touch the same
queries. Every finding is pinned by a test that fails without the fix.

**Tech Stack:** Go 1.26, chi + HUMA, sqlc, testify, golangci-lint v2.12.2,
`github.com/ncruces/go-sqlite3`.

---

## The findings, and what fixed them

### The tables that grew without bound

| Finding | Fix | Pinned by |
|---|---|---|
| `rota_assignments` grew by two rows a business day and nothing removed them | `Database.PruneOldAssignments` runs in the daily cleanup, on the leave retention horizon | `internal/database/rota_prune_test.go` |
| `leave_proposals` kept every request for ever, while the absence it produced was deleted 90 days after it ended | `Database.DeleteOldDecidedLeaveProposals` deletes the decided requests whose absence is gone; a request waiting for a decision, or whose leave is still on file, is kept | `internal/database/leave_proposals_purge_test.go` |
| Five columns are compared with `julianday()` but had no index | Migration `000037` adds the expression indexes | — |
| Two pending swaps could exist for the same WFH row | Migration `000038` adds the partial unique index; the insert maps the violation to `ErrWFHSwapExists` | `internal/database/wfh_swap_unique_test.go` |
| A request did not record who filed it | Migration `000039` adds `leave_proposals.created_by` and `leave_records.filed_by` | — |

### The races

| Finding | Fix | Pinned by |
|---|---|---|
| The WFH settlement and a notification could interleave on a half-written row | The settlement runs under `settleMu`; the notifier is read under `notifierMu` | `internal/wfh` suite |
| `Scheduler.Stop()` waited for a tick it could not cancel | The scheduler owns a context; `Stop()` cancels it before the wait | `internal/wfh/scheduler_test.go` |
| The holiday scheduler could not be started twice, and `ForceFetch` misused the `WaitGroup` | `Start()` re-creates the stop channel; `ForceFetch` holds the lock across the `wg.Go` | `internal/holiday/scheduler_test.go` |
| The WFH scheduler started before the server's notifier was wired | The scheduler starts in `Server.Start()`, not in `NewServer` | `internal/api` suite |

### The web surface

| Finding | Fix | Pinned by |
|---|---|---|
| `/leave/impact?start_date=0001-01-01&end_date=9999-12-31` walked two and a half million business days | The guidance range is bounded by the history window and the planning horizon | `internal/web/leave_impact_bounds_test.go` |
| The swap tooltip cost three queries per swapped day | One query for the whole window: `Database.GetAcceptedSwapsForAssignments` | `internal/web/swap_tooltip_test.go` |
| A leave could run until 2099 — 73,000 covers | The leave range is bounded by the schedule generator's own bound (`rota.MaxScheduleRangeDays`) | `internal/web/leave_guards_test.go` |
| A leave row that is not there was a 500 | `ErrLeaveNotFound` → 404 | `internal/web/leave_guards_test.go` |
| The requests page read the whole leave table to show one member's rows | `Database.GetLeaveRecordsByMember` | `internal/database` suite |
| The approval queue rebuilt every day for every request | One load and one set of day states for the whole queue | `internal/web/leave_guidance_test.go` |
| Twelve admin handlers had no guard of their own | `requireAdminSession`: 401 for a missing session, 403 for a non-admin, before the form body is parsed | `internal/web/admin_guard_test.go` |
| A denial reason was unbounded | 500 characters | `internal/web/leave_proposal_decisions_test.go` |
| A duplicate email was a 500 | `ErrTeamMemberExists` → 400 | `internal/database/db_test.go` |
| A second pending swap was a 500 | The unique index's violation → the "already pending" answer | `internal/database/wfh_swap_unique_test.go` |
| A failure showed the reader the database's own words | The messages are mapped; the raw text stays in the log | `internal/web/error_message_test.go` |
| A redirect carried an outcome nobody read | One flash mechanism; the outcome reaches the page it lands on | `internal/web/flash_outcome_test.go` |
| `POST /calendar/subscriptions` answered 200 and did nothing | The route is gone; the page is a GET | `internal/web/route_audit_test.go` |

### The API and the auth surface

| Finding | Fix | Pinned by |
|---|---|---|
| The rota was served to an anonymous visitor | The dashboard answers 503 when no auth is configured | `internal/web/dashboard_no_auth_test.go`, `internal/api/no_auth_roster_test.go` |
| Every 500 body carried the raw SQLite error | `internalError` / `badRequest` carry the message alone | `internal/api/error_body_test.go` |
| The OAuth callback accepted a provider the state did not name | The state cookie carries the provider; a mismatch is refused | `internal/auth/oauth_callback_provider_test.go` |
| The OAuth token-store failure was discarded | It is logged, and the login still succeeds | `internal/auth/oauth_token_store_test.go` |
| The one-click unsubscribe GET wrote | The GET renders a confirmation page; only the POST writes | `internal/web/unsubscribe_get_test.go` |
| A spoofed `X-Forwarded-For` bought a fresh rate-limit bucket | The bucket keys on the right-most element | `internal/ratelimit/forwarded_key_test.go` |
| A missing session in a handler produced a bare 500 | The panic carries a diagnosable value the recovery middleware shows | `internal/web/middleware_diagnosable_test.go` |

### The CLI

| Finding | Fix | Pinned by |
|---|---|---|
| `reassign-covers`, `schedule generate`, `wfh purge` and `swap reconcile` ran under a live server | They refuse while the server holds the lock | `cmd/audit_lock_test.go` |
| `wfh purge --before` accepted a cutoff in the future | The cutoff must be before today | `cmd/audit_lock_test.go` |

---

## Deliberate deviations

Two findings were not fixed as the audit proposed, and both are recorded here rather than
half-done:

1. **`rota_assignments` is not pruned by the reconciler.** The audit proposed pruning
   assignments a swap still referenced. The reconciler and the swap reconcile read the
   assignments, so a prune that ran against them would delete a row a swap points at.
   The prune runs on the retention horizon instead, where nothing reads the rows any
   more.
2. **`leave_proposals` keeps a decided request whose absence is still on file.** The
   absence points back at the request (`source_proposal_id`); deleting the request would
   leave the absence without its author.

## The gate

`go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`,
`go test -tags=e2e -count=1 ./internal/e2e/...`, `golangci-lint run` (0 issues) and the
dead-code gate (empty baseline) all pass.
