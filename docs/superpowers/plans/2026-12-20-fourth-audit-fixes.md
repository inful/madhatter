# Fourth Audit Fixes Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Fix all 30 findings of the fourth repo audit (v0.48.13) — the identity layer, the seat-cap picker, the notification delivery, and the seams the third round's own fixes left behind.

**Architecture:** Four workstreams with non-overlapping file ownership, run in parallel on four branches, each opened as its own PR against `main` and merged by squash. The workstreams never touch the same file, so they never conflict; the one shared artefact — `internal/database/sqlc/querier.go`, which `sqlc generate` rewrites wholesale — is regenerated once on `main` after the merges.

**Tech Stack:** Go 1.26, chi + HUMA, sqlc, testify, golangci-lint v2.12.2, `github.com/ncruces/go-sqlite3`.

**Spec:** This plan. The findings it implements are the 30 in the fourth audit report (Must fix 1–8, Should fix 9–20, Nice to have 21–30).

## Global Constraints

- Go 1.26. Tests first: no production change without a failing test that was watched fail for the right reason.
- `gofmt -l .` clean, `golangci-lint run` 0 issues, `go test -count=1 ./...` green (the whole suite), `go build ./...` OK, before every push.
- Conventional commits; stage only your own files.
- Smallest fix; prefer deleting code; never add a layer; no new dependency.
- The app has **one** server process and one SQLite file. "One process" is the load assumption — a fix that only holds with two processes is not a fix.
- The HAT moniker is the project's word for on-call duty. Do not rename it.
- A `shortcut:` / `ponytail:` comment naming its limit is a decision, not a defect. Leave them.
- Never call a helper "refactored" without a test that pins the old behaviour.

## Review Focus

- **A pending sign-up.** A user who has not been approved must not appear on the rota, in the dashboard, or in any calendar feed. (Task 1)
- **One broken OAuth provider.** A missing `GITLAB_CLIENT_SECRET` must not take `FORGEJO_*` down with it, and must never leave the rota readable without a login. (Task 2)
- **A leaked bearer token.** Revoking a token must actually stop it, including from minting a replacement. (Task 3)
- **A same-site sibling origin.** A subdomain of the app's own domain must not be able to make a logged-in user's browser write to the API. (Task 4)
- **The documented reverse proxy.** Every request arrives from the proxy's address, so a per-IP rate limit must not become a per-team limit. (Task 5)
- **An RFC 8058 mail client.** The POST a mail client makes to the one-click unsubscribe URL must work, not 403. (Task 6)
- **A member who is on leave.** They must not also be recorded as working from home, and their quota must not be spent on the day they are away. (Task 11)
- **A weekend.** A Saturday WFH request must not be approved and must not eat a quota day. (Task 11)
- **A contractual recurring day.** A member's agreed Wednesday must survive an ad-hoc request for the same date. (Task 11)
- **A member who withdrew their WFH.** The seat-cap picker must still meet the cap for that day. (Task 9)
- **A finished absence.** Its cover must survive the next server start. (Task 13)
- **An expired API token.** It must stop working and be pruned. (Task 3, Task 14)
- **A dead outbox row.** It must not keep the recipient's address and rendered body for ever. (Task 14)
- **A large date range.** Every surface that generates a schedule must refuse a range it cannot honour — the web form, the CLI and the API. (Task 8)
- **A member name with a newline.** It must not be able to forge a calendar event. (Task 7)

---

### Task 1: A pending sign-up stays off the rota

**Files:**
- Modify: `internal/auth/user_service.go:96-121,137-140`
- Modify: `internal/database/sqlc/queries/team_members.sql`
- Modify: `internal/web/user_admin_handlers.go` (the approve path)
- Test: `internal/auth/user_service_test.go` (or the existing auth integration test file)

**Interfaces:**
- Consumes: `db.AddTeamMember(ctx, memberID, name, email, birthdate, isActive)` — the signature gains a `isActive bool`; the sqlc query `AddTeamMember` gains an `is_active` column.
- Produces: `db.ActivateTeamMember(ctx, id)` — already exists, called by the approve handler.

- [ ] **Step 1: Write the failing test** — `EnsureTeamMember(ctx, userInfo, false)` on a fresh database, then assert `db.GetActiveTeamMembers(ctx)` is **empty** and the member row has `is_active = 0`.
- [ ] **Step 2: Run it to verify it fails** — `go test -count=1 -run TestEnsureTeamMember ./internal/auth/` — expected FAIL: the member comes back active.
- [ ] **Step 3: Implement** — in `internal/database/sqlc/queries/team_members.sql` change `AddTeamMember` to insert `is_active` explicitly; in `internal/database/db.go` change `AddTeamMember` to take `isActive bool` and pass it through. In `internal/auth/user_service.go`, `insertTeamMember` must receive the `isActive` argument of `EnsureTeamMember` and store `false` for a pending user. In `internal/web/user_admin_handlers.go`, the approve handler must call `db.ActivateTeamMember(ctx, memberID)` for the member it approves.
- [ ] **Step 4: Find every other `AddTeamMember` caller and pass the right value** — the CLI `team add` and the web admin form create **approved** members, so they pass `true`. Grep for `AddTeamMember(` and fix all call sites; the build must compile.
- [ ] **Step 5: Run test to verify it passes** — `go test -count=1 ./internal/auth/ ./internal/database/ ./internal/web/` — expected PASS.
- [ ] **Step 6: Commit** — `git add internal/auth internal/database internal/web && git commit -m "fix(auth): a pending sign-up is not on the rota"`

### Task 2: One broken OAuth provider does not disable auth

**Files:**
- Modify: `internal/auth/config.go:114-125` (Validate)
- Modify: `internal/api/auth_setup.go:67-75` (setupProductionAuth)
- Test: `internal/api/auth_setup_test.go`

**Interfaces:**
- Consumes: `auth.AuthConfig.Validate() error` — the semantics change: it returns an error only when **no** provider is usable; per-provider problems are reported, not fatal.
- Produces: `auth.AuthConfig.Validate() (usable []string, err error)` — or an equivalent that names the providers that are usable.

- [ ] **Step 1: Write the failing test** — a config with `FORGEJO_*` complete and `GITLAB_CLIENT_SECRET` missing: assert the Forgejo provider **is** registered and the server's auth manager is non-nil.
- [ ] **Step 2: Run it to verify it fails** — expected FAIL: no providers survive.
- [ ] **Step 3: Implement** — split the per-provider check out of `Validate` so each provider is validated on its own; `setupProductionAuth` keeps every provider that validates and returns the nils only when none is usable. When none is usable the server must **refuse to start in production** — log an error and fail the start, not three WARN lines and an open dashboard. Development mode (`--development`) keeps working.
- [ ] **Step 4: Run test to verify it passes** — `go test -count=1 ./internal/api/ ./internal/auth/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "fix(auth): one broken provider no longer takes the whole app down"`

### Task 3: A bearer token cannot mint a replacement for itself

**Files:**
- Modify: `internal/auth/middleware.go:99-151` (authenticateOptional)
- Modify: `internal/api/server.go:580-634` (the three token handlers)
- Modify: `internal/api/operations.go:189-235` (the token operations' declared security)
- Test: `internal/api/handlers_token_test.go` (new) and `internal/auth/middleware_test.go`

**Interfaces:**
- Consumes: `auth.UserContextKey` — the value gains a second context key, `auth.AuthMethodContextKey`, holding the string `"session"` or `"bearer"`.
- Produces: `auth.AuthMethod(ctx) string` — `"session"`, `"bearer"` or `""` when unauthenticated.

- [ ] **Step 1: Write the failing test** — mint a token with a session cookie, then `POST /api/v1/tokens/generate` with `Authorization: Bearer <that token>`: assert the response is **403** and no new token row exists. Also assert `GET /api/v1/tokens` with a bearer is 403.
- [ ] **Step 2: Run it to verify it fails** — expected FAIL: 200 and a token minted.
- [ ] **Step 3: Implement** — in `authenticateOptional` record which credential authenticated the request; in the three token handlers refuse when the method is `"bearer"`. Update the OpenAPI declarations to match the runtime (`sessionAuth` only).
- [ ] **Step 4: Run test to verify it passes** — `go test -count=1 ./internal/api/ ./internal/auth/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "fix(api): a bearer token cannot mint more tokens"`

### Task 4: The API's cookie-authenticated writes need a CSRF token

**Files:**
- Modify: `internal/api/server.go:184-190` (the parent router's middleware chain)
- Modify: `internal/api/web_routes.go:43` (where the web router is mounted)
- Test: `internal/api/security_http_integration_test.go`

**Interfaces:**
- Consumes: `web.CSRFMiddleware()` — the web package's CSRF middleware must become **exported** so the API package can install it on the parent router.
- Produces: `web.CSRFMiddleware() func(http.Handler) http.Handler`

- [ ] **Step 1: Write the failing test** — `POST /api/v1/team` with only a `session_token` cookie and no `csrf_token`: assert **403** and that no member row was created. Then the same request with a matching cookie **and** form token: assert 200.
- [ ] **Step 2: Run it to verify it fails** — expected FAIL: 200 and a member created.
- [ ] **Step 3: Implement** — export the CSRF middleware from `internal/web` and install it on the **parent** router in `internal/api/server.go`, before the API operations are registered. The web sub-router keeps its own installation or drops it (one is enough — do not install it twice on the same path).
- [ ] **Step 4: Run test to verify it passes** — `go test -count=1 ./internal/api/ ./internal/web/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "fix(api): the API's cookie writes need a CSRF token"`

### Task 5: The rate limiters key on the client, not the proxy

**Files:**
- Modify: `internal/ratelimit/ratelimit.go:219-232`
- Modify: `internal/api/rate_limit.go:25`
- Modify: `internal/web/routes.go:45-54`
- Test: `internal/ratelimit/ratelimit_test.go`, `internal/api/security_http_integration_test.go`

**Interfaces:**
- Consumes: `ratelimit.MiddlewareFactoryWithKey(limiter, keyFunc)` — already exists; use it for both limiters.
- Produces: `ratelimit.ClientKeyFromRequest(r *http.Request) string` — the forwarded client IP when a trusted proxy sets one, the peer address otherwise.

- [ ] **Step 1: Write the failing test** — a request carrying `X-Forwarded-For: 203.0.113.9` must get its **own** bucket; two requests with different forwarded IPs must not share one.
- [ ] **Step 2: Run it to verify it fails** — expected FAIL: both share the peer-address bucket.
- [ ] **Step 3: Implement** — key the token limiter on the authenticated user id (the handler knows it); key the login limiter on the forwarded client IP. Keep the peer address as the fallback when no forwarded header is present.
- [ ] **Step 4: Run test to verify it passes** — `go test -count=1 ./internal/ratelimit/ ./internal/api/ ./internal/web/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "fix(ratelimit): the buckets key on the client, not the proxy"`

### Task 6: The one-click unsubscribe POST is not refused

**Files:**
- Modify: `internal/web/csrf.go` (the middleware's method/path check)
- Test: `internal/web/handlers_test.go` or a new `internal/web/unsubscribe_test.go`

**Interfaces:**
- Consumes: nothing new.
- Produces: nothing new — the CSRF middleware skips the check for the `/unsubscribe` path.

- [ ] **Step 1: Write the failing test** — through the real router: `POST /unsubscribe?token=<valid>` with **no** CSRF cookie or form field: assert **200** and that the member's `email_enabled` is now 0. The GET must keep working.
- [ ] **Step 2: Run it to verify it fails** — expected FAIL: 403 "CSRF token missing."
- [ ] **Step 3: Implement** — in `csrfMiddleware`, skip the token check when the request path is `/unsubscribe`. The HMAC token is the only auth there and there is no session to forge. `/unsubscribe/resume` is a **POST** and is a state change — it must keep its CSRF protection; only the one-click unsubscribe path is exempt.
- [ ] **Step 4: Run test to verify it passes** — `go test -count=1 ./internal/web/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "fix(web): the one-click unsubscribe POST is not refused"`

### Task 7: The API's ICS feed uses the shared generator

**Files:**
- Modify: `internal/api/handlers_calendar.go:73-132` (delete the hand-rolled body)
- Modify: `internal/api/handlers_team.go` (the add/update team handlers)
- Modify: `internal/web/team_handlers.go:304-310,313-321` (the control-character check moves out of package `web`)
- Create: `internal/database/validate.go` (the shared control-character check)
- Test: `internal/api/handlers_calendar_test.go`

**Interfaces:**
- Consumes: `calendar.GenerateICalForTokenWithOptions(ctx, db, token, lookaheadDays, opts)` — already exists; the API stops hand-rolling ICS.
- Produces: `database.RejectControlCharacters(field, value string) error` — the shared check, called by both the web and the API team handlers.

- [ ] **Step 1: Write the failing test** — (a) Alice has the HAT day and Bob covers it: the API's ICS feed must **not** contain `HAT day (Alice)` (the web feed's behaviour). (b) a member name containing `\r\n` must be **rejected** by `POST /api/v1/team` with 400.
- [ ] **Step 2: Run it to verify it fails** — expected FAIL on both counts.
- [ ] **Step 3: Implement** — delete the hand-rolled ICS body in `internal/api/handlers_calendar.go` and call `calendar.GenerateICalForTokenWithOptions` with the same options the web handler builds. Move `rejectControlCharacters` to `internal/database/validate.go` as `RejectControlCharacters` and call it from both surfaces. Add the per-token feed rate limiter the web feeds already have (Task 12's sibling — the limiter lives in `internal/web/routes.go`; the API needs the same limiter on its own route, keyed on the token).
- [ ] **Step 4: Run test to verify it passes** — `go test -count=1 ./internal/api/ ./internal/web/ ./internal/calendar/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "fix(api): the API's ICS feed uses the shared generator"`

### Task 8: Every surface refuses a schedule range it cannot honour

**Files:**
- Modify: `internal/api/handlers_schedule.go:26-58`
- Test: `internal/api/handlers_schedule_test.go`

**Interfaces:**
- Consumes: the same bound the web handler and the CLI use — `maxScheduleRangeDays = 366`. The API must use the same number; export it from one place (`internal/rota`) so the three surfaces cannot drift.
- Produces: `rota.MaxScheduleRangeDays` — the exported constant.

- [ ] **Step 1: Write the failing test** — `POST /api/v1/schedule/generate` with `start_date=1900-01-01, end_date=2100-01-01`: assert **400** and that no assignment row was written.
- [ ] **Step 2: Run it to verify it fails** — expected FAIL: 200 and rows written.
- [ ] **Step 3: Implement** — refuse a range longer than the bound, and a range that ends before it starts, exactly as the web handler does. Move the constant so the web, the CLI and the API share one value.
- [ ] **Step 4: Run test to verify it passes** — `go test -count=1 ./internal/api/ ./internal/web/ ./cmd/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "fix(api): the schedule generator refuses an unbounded range"`

### Task 9: The seat-cap picker meets the cap

**Files:**
- Modify: `internal/wfh/service_picker.go:66-84,125-156`
- Modify: `internal/wfh/cohort.go:206-225`
- Test: `internal/wfh/service_picker_test.go`

**Interfaces:**
- Consumes: `Cohort.Candidates()` — the candidate pool must exclude a member who has **any** row for that date, not only an approved one.
- Produces: `Cohort.RequestedOn(date string) map[string]struct{}` — the set of members with any row for the date.

- [ ] **Step 1: Write the failing test** — 3 members, seat cap 2, Alice has a **withdrawn** WFH row for the date: after the picker runs, assert **2** members have an `assigned` row for that date (today: 0). Repeat with a **pending** row.
- [ ] **Step 2: Run it to verify it fails** — expected FAIL: 0 assigned rows.
- [ ] **Step 3: Implement** — in `insertPicks`, walk the ordered candidate list until the required number of rows **actually land**; a duplicate is skipped and the next candidate is taken (and the skip is logged). In `Cohort.Candidates()`, exclude a member who has any row for that date, so the pool is not seeded with candidates that cannot be picked.
- [ ] **Step 4: Run test to verify it passes** — `go test -count=1 ./internal/wfh/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "fix(wfh): the picker meets the seat cap"`

### Task 10: A disabled WFH feature writes nothing and never panics

**Files:**
- Modify: `internal/web/wfh_handlers.go:132-156`
- Modify: `internal/web/wfh_swap_handlers.go:100-104`
- Test: `internal/web/wfh_handlers_test.go`

**Interfaces:**
- Consumes: nothing new.
- Produces: nothing new.

- [ ] **Step 1: Write the failing test** — with `h.wfhService == nil`: (a) `POST /wfh/request` must be refused (503) and write **no** row; (b) `GET /wfh/{id}/swap` must return an error page, not panic (the test must not see a panic; assert the status is 500 or 503, not a recovered panic).
- [ ] **Step 2: Run it to verify it fails** — expected FAIL: a row is written, and the swap form panics.
- [ ] **Step 3: Implement** — in the web request handler, return an error when `h.wfhService == nil`, before any check or write (the API's twin already does this). In the swap form handler, move the nil check **above** the `EligibleSwapTargets` call.
- [ ] **Step 4: Run test to verify it passes** — `go test -count=1 ./internal/web/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "fix(web): a disabled WFH feature writes nothing"`

### Task 11: The settlement refuses leave conflicts, weekends and contractual days

**Files:**
- Modify: `internal/wfh/service.go:1203-1246` (settleDate)
- Modify: `internal/database/wfh_crud.go:79-93` (validateRequestDate)
- Modify: `internal/database/wfh.go` (the recurring-contract-day check)
- Test: `internal/wfh/service_test.go`, `internal/database/wfh_test.go`

**Interfaces:**
- Consumes: `database.ErrWFHRecurringContractDay` — already declared and mapped to 409; nothing ever returns it. `Cohort.OnLeave` — the set of members away on the date.
- Produces: `db.CreateWFHRequest` must return `ErrWFHRecurringContractDay` when the date is the member's contractual recurring weekday.

- [ ] **Step 1: Write the failing tests** — (a) Alice is on leave and requests WFH for the same day: the settlement must **not** approve it (it is denied with a reason, or dropped) and her quota `used` must stay 0. (b) a **Saturday** request: refused, and no quota spent. (c) a member whose contractual Wednesday is 10 days out requests that Wednesday ad hoc: `CreateWFHRequest` returns `ErrWFHRecurringContractDay`.
- [ ] **Step 2: Run them to verify they fail** — expected FAIL on all three.
- [ ] **Step 3: Implement** — (a) in `settleDate`, skip (or deny) a pending request whose member is in `cohort.OnLeave` for that date. (b) in `validateRequestDate`, reject a weekend the way a holiday is rejected. (c) in `CreateWFHRequest`, reject a date the member's own recurring weekdays cover.
- [ ] **Step 4: Run tests to verify they pass** — `go test -count=1 ./internal/wfh/ ./internal/database/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "fix(wfh): the settlement refuses leave conflicts and weekends"`

### Task 12: The floor and the cap agree on one headcount

**Files:**
- Modify: `internal/wfh/service.go:1261-1267,1509-1516`
- Modify: `internal/wfh/service_picker.go:57-84`
- Modify: `internal/wfh/cohort.go` (the on-site pool)
- Modify: `internal/wfh/config.go` (Validate)
- Test: `internal/wfh/service_test.go`

**Interfaces:**
- Consumes: `Cohort.OnSite` — the pool that excludes permanently-remote members.
- Produces: `Service.MinOnsiteCount(pool int) int` — the floor for a given pool size.

- [ ] **Step 1: Write the failing test** — 10 active members, 6 permanently remote: assert the settlement does **not** deny every request ("coverage would drop below the minimum") and that the picker does not leave the office below the floor. Also assert `Config.Validate()` rejects `SeatCap < MinOnsiteCount` for the configured team size.
- [ ] **Step 2: Run it to verify it fails** — expected FAIL.
- [ ] **Step 3: Implement** — compute the floor against the on-site-eligible pool (active − permanently remote), count permanently-remote members as always-away in `settlementBounds`, and make the picker refuse to assign below the floor. Add the cap-vs-floor check to `Config.Validate()`.
- [ ] **Step 4: Run test to verify it passes** — `go test -count=1 ./internal/wfh/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "fix(wfh): the floor and the cap count the same people"`

### Task 13: A finished absence keeps its cover

**Files:**
- Modify: `internal/rota/maintenance.go:452-491,523` (the reconciler's leave index)
- Modify: `internal/rota/reassign.go:82,155-160`
- Test: `internal/rota/regenerate_swap_test.go` (or a new `internal/rota/completed_leave_test.go`)

**Interfaces:**
- Consumes: the leave index the reconciler builds — it must include **completed** leave, so the cover of a finished absence is not judged stale.
- Produces: a query or filter that returns leave regardless of status for the reconciler.

- [ ] **Step 1: Write the failing test** — Alice away on a weekday with Bob covering; mark the leave `completed`; run `ReassignCovers`; assert the **cover row still exists** and the day still has a cover.
- [ ] **Step 2: Run it to verify it fails** — expected FAIL: the cover is deleted.
- [ ] **Step 3: Implement** — the reconciler's leave index must see completed leave. Either the query stops filtering `status != 'completed'`, or the reconciler skips ranges whose leave is completed. Do not delete the cover of an absence that is over.
- [ ] **Step 4: Run test to verify it passes** — `go test -count=1 ./internal/rota/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "fix(rota): a finished absence keeps its cover"`

### Task 14: The outbox purges dead rows too, and the API tokens are pruned

**Files:**
- Modify: `internal/database/sqlc/queries/notification_outbox.sql:56-57`
- Modify: `internal/database/sqlc/queries/api_tokens.sql`
- Modify: `internal/api/server.go:349-369` (runDailyCleanup)
- Test: `internal/database/notification_outbox_test.go`

**Interfaces:**
- Consumes: `PurgeSentOutboxEntries` — its predicate must cover `status = 'dead'` as well as `'sent'`.
- Produces: `db.CleanupExpiredTokens(ctx)` — already exists; the daily cleanup must call it.

- [ ] **Step 1: Write the failing test** — a row with `status='dead'` and an old `created_at`: after the purge, assert it is gone. A `sent` row with an old timestamp is still purged.
- [ ] **Step 2: Run it to verify it fails** — expected FAIL: the dead row survives.
- [ ] **Step 3: Implement** — extend the purge predicate to `status IN ('sent','dead')`; call `CleanupExpiredTokens` from `runDailyCleanup` so expired API tokens are pruned daily, not only by the admin endpoint.
- [ ] **Step 4: Run test to verify it passes** — `go test -count=1 ./internal/database/ ./internal/api/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "fix(notify): the outbox purges dead rows and expired tokens"`

### Task 15: The calendar feed does not re-run the picker per date

**Files:**
- Modify: `internal/calendar/presence.go:182-227`
- Modify: `internal/web/calendar_handlers.go:205-240`
- Test: `internal/calendar/ical_test.go`

**Interfaces:**
- Consumes: `presenceBuilder.RefreshFor(ctx, date)` — the mutating path (materialise + pick). The feed needs the read-only path.
- Produces: `presenceBuilder.SnapshotFor(ctx, date) (*presenceSnapshot, error)` — the read-only snapshot, no materialisation and no picker.

- [ ] **Step 1: Write the failing test** — a feed request must not create an `assigned` WFH row and must not re-materialise a recurring row (assert the row count before and after is unchanged); the snapshot must still be correct.
- [ ] **Step 2: Run it to verify it fails** — expected FAIL: rows appear.
- [ ] **Step 3: Implement** — the calendar path uses the read-only snapshot; the WFH scheduler keeps ownership of materialisation and assignment. The same three queries must not run twice per date.
- [ ] **Step 4: Run test to verify it passes** — `go test -count=1 ./internal/calendar/ ./internal/web/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "fix(calendar): the feed does not run the picker per date"`

### Task 16: The CLI WFH report tells the truth

**Files:**
- Modify: `cmd/root.go:861-880,895-915`
- Test: `cmd/` (a new test file next to the other command tests)

**Interfaces:**
- Consumes: `notify.LoadConfigFromEnv()` — the CLI must use the **server's** channel configuration, or at least report a mismatch.
- Produces: `notify.BuildChannelNotifier(db, cfg)` — the shared notifier construction, so the CLI and the server cannot drift (it replaces both copies of the wiring).

- [ ] **Step 1: Write the failing test** — with the notifier build failing, the command must exit **non-zero** and must not print "approved".
- [ ] **Step 2: Run it to verify it fails** — expected FAIL: it prints success and exits 0.
- [ ] **Step 3: Implement** — a notifier that cannot be built is fatal in the CLI (exit 1 with the reason). Extract the notifier construction into `internal/notify` so the CLI and the server share it. Document in the CLI help that the command needs the server's `NOTIFY_*` environment.
- [ ] **Step 4: Run test to verify it passes** — `go test -count=1 ./cmd/ ./internal/notify/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "fix(cli): the WFH report says when it could not notify"`

### Task 17: The last-admin guard is one statement

**Files:**
- Modify: `internal/web/team_handlers.go:507-522,549-563`
- Modify: `internal/database/sqlc/queries/users.sql:38-49`
- Test: `internal/web/team_handlers_test.go`

**Interfaces:**
- Consumes: `DeactivateUserUnlessLastAdmin` — the same shape for the demotion path: `DemoteUserUnlessLastAdmin(ctx, userID) error`.
- Produces: `db.DemoteUserUnlessLastAdmin(ctx, userID) error` — refuses the write when the count would drop to 0.

- [ ] **Step 1: Write the failing test** — one admin demotes themselves: the write must be refused and the user must still be an admin.
- [ ] **Step 2: Run it to verify it fails** — expected FAIL: the demotion goes through.
- [ ] **Step 3: Implement** — one statement that refuses the write when the count would drop to zero, like `DeactivateUserUnlessLastAdmin`.
- [ ] **Step 4: Run test to verify it passes** — `go test -count=1 ./internal/web/ ./internal/database/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "fix(web): the last-admin guard is one statement"`

### Task 18: The co-presence backfill and the settlement tick stop doing O(n²) work

**Files:**
- Modify: `internal/wfh/service.go:618-635,674-715`
- Modify: `internal/wfh/service_picker.go:194-219`
- Modify: `internal/wfh/service.go:1526-1558` (the priority sort)
- Modify: `internal/wfh/service.go:1286-1343` (the verdicts)
- Test: `internal/wfh/service_test.go`

**Interfaces:**
- Consumes: `db.InsertWFHCoPresencePair` — one pair per call; the day's pairs must go in as one statement.
- Produces: `db.InsertWFHCoPresencePairs(ctx, date, pairs)` — one statement for a day's pairs.

- [ ] **Step 1: Write the failing tests** — (a) a backfill pass over a day that already has rows must write **zero** new statements (assert the statement count with a counting DBTX wrapper). (b) the settlement's verdicts for one date must be a single transaction (assert the row is either fully verdicted or not at all after an injected failure).
- [ ] **Step 2: Run them to verify they fail** — expected FAIL.
- [ ] **Step 3: Implement** — only write a day's pairs when the day has none, and insert them in one statement; fix the loop bound so the pass covers the documented number of working days; make the priority sort one grouped query; wrap one date's verdicts in a transaction.
- [ ] **Step 4: Run tests to verify they pass** — `go test -count=1 ./internal/wfh/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "fix(wfh): the tick stops writing every pair every day"`

### Task 19: The docs match the code

**Files:**
- Modify: `docs/NOTIFICATIONS.md:19-21,28,142-146`
- Modify: `README.md:284-290`
- Modify: `internal/notify/config.go:49` (the struct comment)
- Modify: `internal/wfh/service.go:51-57`, `internal/database/wfh_co_presence.go:118-124` (the comments that claim the opposite)
- Modify: `docs/ASSIGNED_WFH.md` (the cohort and quota sentences)

**Interfaces:**
- Consumes: nothing.
- Produces: nothing.

- [ ] **Step 1: Write the failing test** — a Go test that reads the doc files and asserts the claims that were wrong: `NOTIFY_SMTP_IDENTITY` does **not** default to the username; the README's env table contains `NOTIFY_SMTP_USER`, `NOTIFY_SMTP_PASSWORD` and `NOTIFY_SMTP_IDENTITY`; the notifications doc's WFH-swap row names both the requester and the target.
- [ ] **Step 2: Run it to verify it fails** — expected FAIL on the doc assertions.
- [ ] **Step 3: Fix the docs and the comments** — correct each wrong sentence; fix the two code comments that claim the co-presence cohort degrades to "no score" when it scores against three fixed people; make the code and the doc agree on what a swap costs the target's quota.
- [ ] **Step 4: Run test to verify it passes** — `go test -count=1 ./internal/notify/ ./internal/wfh/` — expected PASS.
- [ ] **Step 5: Commit** — `git commit -m "docs: the notification and WFH docs match the code"`

### Task 20: The lean pass

**Files:**
- Modify: `internal/api/request.go:42-74` and `internal/web/calendar_handlers.go:418-447` (the two near-copy base-URL builders and their two `parseForwardedHeader` copies — one helper)
- Modify: `internal/calendar/ical.go:224-236,874-879` (the three no-op builder methods and their calls)
- Modify: `internal/auth/config.go:24,47` (the dead `CookieName` field)
- Modify: `cmd/root.go:505-528` (the export command's throwaway subscription token; the subscribe command's hardcoded localhost URL)
- Test: `internal/calendar/ical_test.go` (the no-op builders go away)

**Interfaces:**
- Consumes: nothing new.
- Produces: one shared base-URL helper used by both the web and the API.

- [ ] **Step 1: Write the failing test** — where a behaviour is at risk (the base URL and the forwarded header), a test pins it: the same forwarded headers must produce the same base URL from the web and the API surface.
- [ ] **Step 2: Run it to verify it fails** — expected FAIL for the duplication (the two disagree today on the `Forwarded` header's host).
- [ ] **Step 3: Implement** — one base-URL helper, used by both; delete the three no-op builder methods and their call sites; delete the dead `CookieName` field; delete the export command's throwaway `CreateCalendarSubscription` call; make the subscribe command print the server's own base URL instead of a hardcoded localhost.
- [ ] **Step 4: Run test to verify it passes** — `go test -count=1 ./internal/... ./cmd/` — expected PASS, and the deadcode gate must still report nothing.
- [ ] **Step 5: Commit** — `git commit -m "refactor: one base-URL helper, and the dead code goes"`

---

## Workstreams

The twenty tasks split into four workstreams with **no file in common**, so they run in parallel without conflict.

| Workstream | Tasks | Owns |
|---|---|---|
| **A — auth, identity, API auth** | 1, 2, 3, 4, 5 | `internal/auth/**`, `internal/api/auth_setup.go`, `internal/api/operations.go`, `internal/api/server.go`, `internal/api/rate_limit.go`, `internal/ratelimit/**`, `internal/web/routes.go`, `internal/web/handler.go`, `internal/web/user_admin_handlers.go`, `internal/database/sqlc/queries/{team_members,api_tokens}.sql` |
| **B — WFH** | 9, 10, 11, 12, 18 | `internal/wfh/**`, `internal/database/wfh_crud.go`, `internal/database/wfh.go`, `internal/database/sqlc/queries/wfh_*.sql`, `internal/web/wfh_handlers.go`, `internal/web/wfh_swap_handlers.go`, `internal/web/dashboard_data.go` |
| **C — notification & calendar** | 6, 14, 15, 16, 19, 20 | `internal/notify/**`, `internal/calendar/**`, `internal/web/calendar_handlers.go`, `internal/web/csrf.go`, `internal/api/request.go`, `cmd/root.go`, `internal/database/sqlc/queries/notification_outbox.sql`, `docs/NOTIFICATIONS.md`, `README.md` |
| **D — API calendar, schedule, rota** | 7, 8, 13, 17 | `internal/api/handlers_calendar.go`, `internal/api/handlers_team.go`, `internal/api/handlers_schedule.go`, `internal/rota/**`, `internal/web/team_handlers.go`, `internal/database/sqlc/queries/users.sql`, `internal/database/validate.go` |

**Shared artefact:** `sqlc generate` rewrites `internal/database/sqlc/querier.go` wholesale. Two workstreams that add queries will both rewrite it. After the merges, run `sqlc generate` once on `main` and commit the result — that is the only step that resolves it.

## Execution

Four workstreams, each on its own branch off `main`, each opening its own PR. Each PR: build, lint, the whole test suite green, then squash-merge. Then one `sqlc generate` on `main`, then the release tag.

## Self-Review

- **Spec coverage:** all 30 findings map to a task: 1–8 (Must fix) → T1, T2, T3, T4, T5(?), T6, T7, T8. Mapping: #1→T1, #2→T2, #3→T3, #4→T6, #5→T9, #6→T7, #7→T8, #8→T10, #9→T13, #10→T2 (merged into it), #11→T4, #12→T5, #13→T11, #14→T11, #15→T11, #16→T14, #17→T15, #18→T16, #19→T17, #20→T12, #21–#26→T18/T12/T19, #27→T7, #28–#30→T19, plus the lean list → T20. All 30 covered.
- **Step scan:** every step names the file, the signature or the exact change, and the command that proves it. No step says "handle the edge cases".
- **Type consistency:** `auth.AuthMethod(ctx) string` (T3) is the only new cross-task interface; T3 produces it and T3 consumes it. `database.RejectControlCharacters` (T7) is produced and consumed in T7. `rota.MaxScheduleRangeDays` (T8) is produced in T8 and consumed by the web and CLI surfaces in the same task.
- **Review Focus:** each line has a test in the task that owns the code.
- **Proportion:** the plan is 20 tasks × 6 steps; the code it describes is ~30 fixes. Each task is one reviewable deliverable.
