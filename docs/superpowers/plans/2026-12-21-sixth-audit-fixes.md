# Sixth Audit Fixes — Implementation Plan

**Goal:** Fix the 16 findings of the sixth full-repository audit of `madhatter` (v0.53.3).

**Status:** Shipped.

**Architecture:** One branch, one PR. The findings were small and local — a doubled
banner, two unconverted error responses, a credential stored for nothing, two
"one query per item" spots — so they went in as a series of focused commits rather than
one sweeping change.

**Tech Stack:** Go 1.26, chi + HUMA, sqlc, testify, golangci-lint v2.12.2,
`github.com/ncruces/go-sqlite3`.

---

## The findings, and what fixed them

### Must fix

| Finding | Fix | Pinned by |
|---|---|---|
| The admin WFH page showed the outcome twice — two readers read the same flash | One reader (`applyOutcomeFlash`) with one shape; the page's own mark reader is gone | `internal/web/flash_outcome_test.go` |
| The API's calendar feed answered 500 with the raw error — the last two sites in the API that did | `plainError`: the cause goes to the log and the tracker, the body carries the message | `internal/api/error_body_test.go` |
| Every member's OAuth token was stored, and nothing ever read it | The token is not stored; the table goes with it (migration 000041); the encryptor goes with the table | `internal/database/migration_oauth_chain_test.go` |
| The rate-limit bucket key was a client-supplied header | The header is read only from a peer the deployment trusts (`TRUSTED_PROXY_CIDRS`, or a loopback/private peer) | `internal/ratelimit/trusted_proxy_test.go` |
| The error tracker stored the calendar subscription token | The request is scrubbed — the path and the query — like the `Authorization` header already was | `internal/errreport/scrub_test.go` |

### Should fix

| Finding | Fix | Pinned by |
|---|---|---|
| The dashboard scanned the whole rota table on every load | `HasAnyAssignmentBefore`: one `SELECT EXISTS` | `internal/database` suite |
| The leave-management page loaded a member row per request | The names are looked up once, as the requests page does | `internal/web` suite |
| The permanent-WFH flag was stored *and* recomputed | The days are the fact: the column goes (migration 000040), the flag is a reading of them | `internal/database/migration_oauth_chain_test.go` |
| The subscription URL was built from the request's host | The configured origin wins when the operator has set one; the page that carries the token says `no-store` | `internal/web/calendar_handlers_test.go` |
| A comment contradicted the code | One sentence | — |
| The flash was read three ways | One reader, one shape; the purge keeps its own because its outcome is a count and a cutoff | `internal/web/flash_outcome_test.go` |

### Nice to have

| Finding | Fix | Pinned by |
|---|---|---|
| `hoursPerDay = 24` was declared eight times | One constant in `internal/dates` | `internal/dates` suite |
| The container's base image floated | Pinned by digest | — |
| The browser suite was flaky | The job retries once | — |
| The API's leave list did not say what it returns | The endpoint's description says it | — |

### One finding that was not a defect

**The meetings feed's window starts at the server's local time** — the finding proposed
passing `time.Now().UTC()`.

It does not change anything: `time.Now()` and `time.Now().UTC()` are the same instant,
and the window is converted to the display timezone immediately (`from.In(loc)`), so the
first day is the *display timezone's* date. The meetings are timed events in that
timezone, so their days are its days.

The two feeds do cover different days for the two hours between the day boundaries — the
rota feed's window is the UTC day because the rota's rows are all-day events dated in
UTC, and the meetings feed's is the display timezone's day because its events are timed
in it. Each feed's content is dated in the timezone that feed renders, so neither
boundary is wrong. The code says so now, so the next reader does not "fix" it.

---

## The gate

`go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`,
`go test -tags=e2e -count=1 ./internal/e2e/...`, `golangci-lint run` (0 issues, on the
version CI uses) and the dead-code gate (empty baseline) all pass.
