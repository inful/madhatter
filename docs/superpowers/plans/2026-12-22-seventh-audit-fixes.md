# Seventh Audit Fixes — Implementation Plan

**Goal:** Fix the 24 findings of the seventh full-repository audit of `madhatter` (v0.54.1).

**Status:** Shipped.

**Architecture:** One branch, one PR. The findings are small and local — a wrong date
comparison, a dropped column, a crashed server, a hole next to the approval queue — so
they went in as a series of focused commits rather than one sweeping change. The one
schema change (migration 000042) carries two changes that belong together: the R2 cover
rotation anchors on a member instead of a slot, and the write-only reassign checkpoint
goes with it.

**Tech Stack:** Go 1.26, chi + HUMA, sqlc, testify, golangci-lint v2.12.2,
`github.com/ncruces/go-sqlite3`.

---

## The findings, and what fixes them

### Must fix

| Finding | Fix | Pinned by |
|---|---|---|
| Every approved leave request is drawn twice in the planning chart | The three leave wrappers copy `source_proposal_id` and `filed_by` again | `internal/database` suite |
| `WFH_PERIOD_DAYS=0` crashes the server on a loop | `ComputePeriodBounds` refuses a period of zero; `Config.Validate` checks it | `internal/wfh` suite |
| A member can change their own approved leave without an admin deciding | The web edit path refuses a date change from a non-admin | `internal/web` suite |
| The WFH calendar feed loses its last day | The query compares dates with `julianday()`, like its twin | `internal/database` suite |

### Should fix

| Finding | Fix | Pinned by |
|---|---|---|
| The restore checks the lock but does not hold it | The restore holds the lock across the apply | `cmd` suite |
| Today's holiday is never "upcoming" | The window starts at today's UTC midnight | `internal/holiday` suite |
| A swap made on the boundary day drops off the page | The query compares timestamps with `datetime()` | `internal/database` suite |
| A subscription made on the cutoff day is deleted a day early | The same `datetime()` comparison | `internal/database` suite |
| A user with no display name can never sign in | The providers fall back to the username | `internal/auth` suite |
| The co-presence backfill writes C(n,2) rows outside a transaction | One transaction per day | `internal/wfh` suite |
| The recurring materializer re-checks every member × weekday every 15 minutes | One query per member for the window | `internal/wfh` suite |
| The R2 cover rotation is anchored on a slot, so a new joiner re-points it | The rotation anchors on the member (migration 000042) | `internal/rota` suite |
| The name check is bypassed by two write paths | The check runs in the database layer and in the sign-up path | `internal/database` + `internal/auth` suites |

### Nice to have

| Finding | Fix | Pinned by |
|---|---|---|
| A February 29 birthday never shows the banner in a non-leap year | `leapDayMMDD` does the collapse it documents | `internal/database` suite |
| The outbox purge deletes the rows its own documentation says it keeps | The stale sentences go | — |
| The fix for the raw 500 in the API has no test | `plainError` joins the existing test | `internal/api` suite |
| `CSRF_ENABLED` is not in the README | One row in the env-var table | — |
| The API guide still tells the operator to set a variable the app deleted | Two lines in `API_AUTH_IMPLEMENTATION.md` | — |
| Dead code with no production caller | Deleted | The dead-code gate |

### Also fixed (the four left out of the report)

- The R2 anchor can move backwards in time; R1 has a guard, R2 did not.
- `internal/web/team_handlers.go` and `internal/web/calendar_handlers.go` still read the
  local clock where the app's day is UTC.
- The comment in `cmd/backup.go` still says a backup holds OAuth tokens.

### One finding that was not a defect

**The web leave paths do not validate `leave_type`** — the report said a bad value
reached the SQL CHECK constraint and answered "Internal server error.".

It does not: the database layer coerces an unknown type to plain leave at the
boundary, on purpose ("Default missing/invalid type to plain leave so older callers
(and any in-flight form code) keep their previous behavior"). A test has pinned that
since it was written. The change was reverted.

---

## The schema change

Migration **000042** touches one table:

- `cover_rotation_state` gains `last_member_id` — the R2 rotation remembers the member
  who covered last, not the slot they held. A slot shifts when somebody joins; a member
  does not.
- `cover_rotation_state` loses `last_index` — the slot is now derived from the member.
- `cover_rotation_state` loses `last_reassign_date` and `last_reassign_index` — the
  reassign checkpoint was written for every cover day and read by nothing. The algorithm
  keeps its own in-memory cursor; the row was a debugging leftover that never worked on
  a fresh database.

---

## The gate

`go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`,
`go test -tags=e2e -count=1 ./internal/e2e/...`, `golangci-lint run` (0 issues, on the
version CI uses) and the dead-code gate (empty baseline) all pass.
