# Ninth Audit Fixes — Implementation Plan

**Goal:** Fix the 20 findings of the ninth full-repository audit of `madhatter` (v0.55.1).

**Status:** In progress.

**Architecture:** One branch, one PR. The findings are small and local — a command that could
lose a backup, an API surface that ran on a second engine, a floor counted from the wrong
pool, a matrix built in local time, and a pile of stale documentation — so they went in as
a series of focused commits rather than one sweeping change.

**Tech Stack:** Go 1.26, chi + HUMA, sqlc, testify, golangci-lint v2.12.2,
`github.com/ncruces/go-sqlite3`.

---

## The findings, and what fixes them

### Must fix

| Finding | Fix | Pinned by |
|---|---|---|
| The backup deletes the last good snapshot before it writes the new one | The snapshot goes to a temp file in the same directory and is renamed over the target — atomic | `internal/database` suite |
| The API's schedule generation runs on a second rota engine | The API writes through the shared maintenance service, like every other surface | `internal/api` suite |
| The leave guidance counts the people who never come on site | The floor is counted from the on-site-eligible pool, like the picker and the dashboard | `internal/web` suite |
| The dashboard's matrix is built in local time | `time.Now().UTC()` — the fifth instance of the same slip | `internal/web` suite |
| The public holiday status still echoes the feed URL | The last error branch drops the URL, like its two siblings | `internal/holiday` suite |

### Should fix

| Finding | Fix | Pinned by |
|---|---|---|
| An API-filed leave request carries no filer | The proposal records who asked | `internal/api` suite |
| The API answers 500 for a leave that is not there | 404, like the update path on the same resource | `internal/api` suite |
| The API answers "success" for rows that are not there | The row is looked up first; a stale id is a 404 | `internal/api` suite |
| One of the two member resolvers turns a database failure into a 403 | One resolver, and it tells "no such member" from "the database is broken" | `internal/api` suite |
| The API's team-member validation is looser than the web's | One exported validator, used by both surfaces | `internal/api` suite |
| The setup guides tell the operator to run a command the CLI rejects | `serve 8080`, not `serve --port 8080` | — |
| The schema-behind warning never fires in a packaged release | The count falls back to the embedded migration set | `internal/database` suite |
| `reassign-covers` and `swap reconcile` exit 0 when they failed | The failures are printed and the exit code is 1 | `cmd` suite |
| The admin WFH reassign sends a second email about the wrong day | The handler's duplicate notification goes; the service's is the correct one | `internal/web` suite |
| The WFH request page turns a busy database into a 500 | The template guards the missing key | `internal/web` suite |
| Deactivating a login leaves the person on the rota | The error is logged, like the sibling path | `internal/web` suite |
| The settle endpoint's spec and its handler disagree about the bearer token | The handler requires a session, as the spec says | `internal/api` suite |

### Nice to have

| Finding | Fix | Pinned by |
|---|---|---|
| The WFH list page prints the raw internal error | The error goes to the log; the page shows a fixed sentence | `internal/web` suite |
| The outbox's due order mixes two timestamp formats | `ORDER BY datetime(next_attempt_at)` | `internal/database` suite |
| Dead code, duplicated work and stale docs | The three dead pieces go, the dashboard's duplicate query goes, and the four wrong doc sentences are corrected | — |

---

## The gate

`go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`,
`go test -tags=e2e -count=1 ./internal/e2e/...`, `golangci-lint run` (0 issues, on the
version CI uses) and the dead-code gate (empty baseline) all pass.
