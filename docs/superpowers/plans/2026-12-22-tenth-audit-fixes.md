# Tenth Audit Fixes — Implementation Plan

**Goal:** Fix the 20 findings of the tenth full-repository audit of `madhatter` (v0.55.2).

**Status:** In progress.

**Architecture:** One branch, one PR. The findings are small and local — an email address
that is the only link between a login and a team member, a shared range rule that quietly
broke a leave edit, a nil service behind an admin button, a set of places where a database
failure is reported as "not found" — so they went in as a series of focused commits rather
than one sweeping change. No schema change.

**Tech Stack:** Go 1.26, chi + HUMA, sqlc, testify, golangci-lint v2.12.2,
`github.com/ncruces/go-sqlite3`.

---

## The findings, and what fixes them

### Must fix

| Finding | Fix | Pinned by |
|---|---|---|
| A member can no longer save any edit to a leave that has already started | The shared range rule skips the backdate check when the range is unchanged, and the date-move refusal comes first | `internal/web` suite |
| The login account and the team member are linked by email alone | The address on file is the identity: the account follows the member, and a provider-side change does not create a second member | `internal/auth` + `internal/database` suites |
| The documented token command names a field the API does not have | `expiry_days` in the three guides; the stale bearer example goes | — |
| `GetLeaveByDate` drops `filed_by` | The shared converter, like the other three readers | `internal/database` suite |
| The admin WFH reassign dereferences a nil service | The 503 guard its two siblings have | `internal/web` suite |

### Should fix

| Finding | Fix | Pinned by |
|---|---|---|
| The API can file a leave request but never see or cancel it | The two missing operations: list the caller's requests, cancel one | `internal/api` suite |
| The swap accept, reject and cancel answer 404 when the database fails | `sql.ErrNoRows` is a 404; anything else is a 500 | `internal/api` suite |
| `POST /api/v1/leave` answers "Unknown team member" when the database fails | The redundant lookup goes; the create path's error is mapped | `internal/api` suite |
| The calendar subscribe answers 500 for a member who is not on file | 400, like the web's path | `internal/api` suite |
| `expires_at` is the local clock labelled `Z` | UTC, computed and formatted | `internal/api` suite |
| The admin's calendar page mints a new public feed per click | The member's existing subscription is reused | `internal/web` suite |
| The batch cover cursor rewinds on an overlapping leave | A cover counter instead of a date delta | `internal/rota` suite |
| The migration runner and the reporter can disagree | The runner takes the on-disk set only when it is not empty | `internal/database` suite |
| The "office chairs" row shows the next business day's headcount | Today's day is counted, or 0 when today is not in the list | `internal/web` suite |
| The background tasks stop before the HTTP server does | The listener shuts down first | `internal/api` suite |
| The CLI's `schedule generate` walks the days it does not need to fill | The maintenance service's "fill gaps", like the web and the API | `cmd` suite |

### Nice to have

| Finding | Fix | Pinned by |
|---|---|---|
| The WFH request form answers a holiday with the wrong message | The error table's own wording | `internal/web` suite |
| The leave-edit modal offers a date change the server refuses | The date inputs are read-only for a member | `internal/web` suite |
| Dead code with a false doc | Two dead methods, their SQL and a stale schema line go | — |
| The same work is done again and again | One feed-options builder, one member list per dashboard, one team read per feed, one ranged materialiser query, and the down-migrations of 000036–000039 are tested | the suites above |

---

## The gate

`go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`,
`go test -tags=e2e -count=1 ./internal/e2e/...`, `golangci-lint run` (0 issues, on the
version CI uses) and the dead-code gate (empty baseline) all pass.
