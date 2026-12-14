# Leave Proposals Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Employees propose their own leave; an admin approves or denies with on-site guidance in front of them; everyone sees every proposal and how it lands on who is on site.

**Architecture:** A new `leave_proposals` table holds intent (`proposed` → `approved` / `denied` / `cancelled`). `leave_records` is untouched and stays the record of reality: approval materialises the proposal into a leave row through the existing `CreateLeaveRecord` → `HandleLeaveChange` path, inside one transaction. Guidance is computed from approved reality (on-site count vs. the floor that already exists for WFH) plus pending proposals, and never blocks a decision.

**Tech Stack:** Go 1.25 · HUMA v2 + go-chi · HTMX server-rendered templates (Bulma) · SQLite via `github.com/ncruces/go-sqlite3` · sqlc typed SQL · golang-migrate migrations · testify · `testing/synctest` for time-bound tests.

**Spec:** `/Users/inful/.opencode/plan/leave-proposals-design.md` — the plan argues from the spec; executors read both. (When implementation starts, move both files to `docs/superpowers/specs/2026-12-14-leave-proposals-design.md` and `docs/superpowers/plans/2026-12-14-leave-proposals.md` and commit them.)

## Global Constraints

- **Never edit `internal/database/sqlc/schema.sql` without a matching migration.** Migrations are the source of truth. The new migration is `000032` (slots 000001–000031 are taken).
- **Foreign keys must be enabled** — `PRAGMA foreign_keys = ON` is set by the DB wrapper; do not add a connection without it.
- **Dates are strings `"2006-01-02"`** in the application layer (`internal/database` wrappers convert sqlc's `time.Time`). The rota/web layers are string-date code; keep new code string-dated.
- **Security contract (AGENTS.md, non-negotiable):** every handler that mutates per-user data returns **401** when the session is missing, checks ownership/role on the **loaded row before parsing the form body**, and coerces a tampered create-with-owner `member_id` to the session's own id. Every such handler needs **two** tests: a form-body test and a **raw-HTTP safety net** built with `httptest.NewRequest` that asserts the failure status *and* that the row on disk is unchanged.
- **CSRF:** every form that POSTs includes the `csrf_token` hidden field (the `csrfToken` template helper). The `csrfMiddleware` enforces it.
- **On-site floor:** reuse the existing config — `WFH_MIN_ONSITE_PERCENTAGE` (default `50`) and `WFH_MIN_ONSITE_ABSOLUTE` (default `1`), via `h.wfhService.MinOnsiteCount(totalActive)`. **No new floor env vars.**
- **New env var:** `LEAVE_PLANNING_MONTHS`, default `12`. Horizon = today + N months.
- **On-site formula:** `onSite(d) = activeMembers − permanentWFH − approvedLeave(d) − approvedWFH(d)`. A pending proposal does **not** reduce it.
- **Verdicts:** `ok` (all pending fits), `warn` (this proposal fits, other pending proposals would break the floor), `below-floor` (this proposal alone breaks the floor). Guidance never blocks approval.
- **No auto-approval.** Every proposal waits for an admin click, including leave starting tomorrow.
- **Failure statuses:** 400 invalid input · 401 no session · 403 wrong role / not the owner · 409 already decided or overlaps existing leave. The handler renders the error into the page it came from **with that status** and leaves the row untouched.
- **Go style:** `gofumpt`, comments end with a period (godot), cyclomatic complexity ≤ 10 per function, `golangci-lint run` clean, `go test ./...` green before every commit.
- **Conventional commits**, stage only the files the task touches (never `git add -A`).
- **Documentation ships in the same commit as the code** (AGENTS.md documentation triggers) — see Task 9.

## Review Focus

Five inputs the spec implies that no task's tests exercise unless stated. Each line is pinned by a test in the task that owns the code.

1. **A proposal spanning a weekend or a public holiday** — the guidance strip must skip non-business days entirely (the engine's `shouldSkipDate` rule: Saturday, Sunday, or a holiday). A member on leave Thu–Mon is absent for 2 business days, not 4.
2. **Two pending proposals from the same member covering the same day** — the member counts **once** in `PendingOthers`; the day must not be marked short twice.
3. **A proposal that abuts an existing leave** (existing leave ends 2026-12-30, proposal starts 2026-12-31) — that is **not** an overlap and must be accepted.
4. **The leavee's own approved WFH on a day they are now on leave** — the auto-withdraw must remove it (they cannot be WFH and on leave), and the member must be notified.
5. **The horizon boundary** — a proposal starting exactly `today + LEAVE_PLANNING_MONTHS` is accepted; one day later is rejected with 400.

---

## File Structure

| File | Responsibility |
|---|---|
| `migrations/000032_add_leave_proposals.{up,down}.sql` | New `leave_proposals` table + `leave_records.source_proposal_id` |
| `internal/database/leave_proposals.go` | Proposal model, status constants, CRUD, overlap checks, `ApproveLeaveProposal` transaction |
| `internal/database/leave.go` | `CreateLeaveRecordFromProposal`, `GetLeaveRecordsInRange`, `HasOverlappingLeave` |
| `internal/database/wfh_crud.go` | `GetApprovedWFHRequestsInRange`, `GetApprovedWFHRequestsByDateOrderedBySettled` |
| `internal/web/leave_guidance.go` | The guidance engine: per-day on-site count, floor, verdicts |
| `internal/web/leave_proposal_handlers.go` | Propose / approve / deny / cancel / queue / impact handlers |
| `internal/web/leave_planning.go` | The board: month builder + handler |
| `internal/web/templates/leave_planning.html` | The board page |
| `internal/web/templates/leave_queue.html` | The admin approval queue |
| `internal/web/templates/leave_impact.html` | HTMX fragment: the impact strip (used by the form and the queue) |
| `internal/web/assets/css/matrix.css` | Matrix styling extracted from `dashboard.html`, served as a static asset and shared by both pages |
| `internal/wfh/service.go` | `WithdrawWFHConflictingWithLeave` — the auto-withdraw |
| `internal/notify/events.go`, `notify.go`, `renderer.go` | `LeaveApproved` / `LeaveDenied` events and templates |
| `docs/LEAVE_PROPOSALS.md` | User-facing feature reference |

---

### Task 1: `leave_proposals` schema and database layer

**Files:**
- Create: `migrations/000032_add_leave_proposals.up.sql`, `migrations/000032_add_leave_proposals.down.sql`
- Create: `internal/database/sqlc/queries/leave_proposals.sql`
- Create: `internal/database/leave_proposals.go`
- Modify: `internal/database/sqlc/schema.sql` (mirror the migration), `internal/database/models.go`
- Test: `internal/database/leave_proposals_test.go`

**Interfaces:**
- Consumes: nothing (first task).
- Produces:
  ```go
  // internal/database/models.go
  const (
      LeaveProposalStatusProposed  = "proposed"
      LeaveProposalStatusApproved  = "approved"
      LeaveProposalStatusDenied    = "denied"
      LeaveProposalStatusCancelled = "cancelled"
  )

  // internal/database/leave_proposals.go
  type LeaveProposal struct {
      ID           string // uuid
      MemberID     string
      StartDate    string // "2006-01-02"
      EndDate      string // "2006-01-02"
      LeaveType    string // database.LeaveTypeLeave | LeaveTypeConference
      Status       string // one of the constants above
      Note         string
      DecidedBy    string // users.id, empty when undecided
      DecidedAt    string // RFC3339, empty when undecided
      DenialReason string
      CreatedAt    string // RFC3339
  }

  var ErrLeaveProposalNotFound     = errors.New("leave proposal not found")
  var ErrLeaveProposalStateConflict = errors.New("leave proposal state conflict")
  var ErrLeaveOverlap              = errors.New("overlapping leave")

  func (db *DB) CreateLeaveProposal(ctx context.Context, p LeaveProposal) (string, error)
  func (db *DB) GetLeaveProposal(ctx context.Context, id string) (*LeaveProposal, error)
  func (db *DB) ListLeaveProposalsByStatus(ctx context.Context, status string) ([]LeaveProposal, error)
  func (db *DB) ListLeaveProposalsInRange(ctx context.Context, status, startDate, endDate string) ([]LeaveProposal, error)
  func (db *DB) TransitionLeaveProposal(ctx context.Context, id, fromStatus, toStatus, decidedBy, denialReason string) error
  func (db *DB) HasOverlappingLeaveProposal(ctx context.Context, memberID, startDate, endDate string) (bool, error)
  // ApproveLeaveProposal creates the leave row and marks the proposal approved in ONE
  // transaction, using the existing sqlc create-leave query with source_proposal_id set.
  func (db *DB) ApproveLeaveProposal(ctx context.Context, proposalID, adminUserID string) (leaveID string, err error)
  ```

- [ ] **Step 1: Write the failing test** — `internal/database/leave_proposals_test.go`:

  - `TestCreateLeaveProposal_DefaultsToProposed` — create with `StartDate`/`EndDate`/`MemberID`; assert the returned id is non-empty, `GetLeaveProposal` returns `Status == LeaveProposalStatusProposed`, and `MemberID`/`StartDate`/`EndDate` round-trip as strings.
  - `TestTransitionLeaveProposal_RejectsWrongFromStatus` — transition a `proposed` row with `fromStatus = LeaveProposalStatusDenied`; assert `errors.Is(err, ErrLeaveProposalStateConflict)` and that the stored status is still `proposed`.
  - `TestTransitionLeaveProposal_SetsDecisionFields` — `proposed → approved` with `decidedBy`; assert status `approved`, `DecidedBy` set, `DecidedAt` non-empty.
  - `TestHasOverlappingLeaveProposal` — two proposals for the same member, `[2026-12-21, 2026-12-23]` and `[2026-12-23, 2026-12-28]`; assert overlap is true. Then a proposal `[2026-12-28, 2026-12-30]` (abuts, does not overlap); assert false. → pins Review Focus #3.
  - `TestApproveLeaveProposal_CreatesLeaveAndMarksApproved` — create a proposal, approve; assert the returned `leaveID` resolves via `GetLeaveByID` with `MemberID`/`StartDate`/`EndDate` matching and `Status == "pending"`, and the proposal is now `approved` with `DecidedBy` set.
  - `TestApproveLeaveProposal_RollsBackWhenLeaveInsertFails` — approve a proposal whose member was deleted (FK) — assert the proposal is still `proposed` (the transaction rolled back).

  Use the package's existing DB fixture helper (`internal/testutil`) as the other `internal/database` tests do.

- [ ] **Step 2: Run the test to verify it fails**

  Run: `go test ./internal/database/ -run 'TestCreateLeaveProposal|TestTransitionLeaveProposal|TestHasOverlappingLeaveProposal|TestApproveLeaveProposal' -v`
  Expected: FAIL — compile error, `undefined: CreateLeaveProposal` etc.

- [ ] **Step 3: Write the migration**

  `migrations/000032_add_leave_proposals.up.sql` — the exact DDL from the spec (the `leave_proposals` table with the two indexes, plus `ALTER TABLE leave_records ADD COLUMN source_proposal_id TEXT REFERENCES leave_proposals(id) ON DELETE SET NULL`).

  `migrations/000032_add_leave_proposals.down.sql` — **drop the column before the table**:
  ```sql
  ALTER TABLE leave_records DROP COLUMN source_proposal_id;
  DROP TABLE IF EXISTS leave_proposals;
  ```
  (`000021_add_leave_type.down.sql` already uses `DROP COLUMN`, so the embedded SQLite supports it. `leave_proposals` has no FK pointing at `leave_records`, so no table rebuild is needed.)

- [ ] **Step 4: Mirror the migration in `internal/database/sqlc/schema.sql`** — add the `leave_proposals` table and the `source_proposal_id` column to the `leave_records` table exactly as the migration defines them.

- [ ] **Step 5: Write the sqlc queries** — `internal/database/sqlc/queries/leave_proposals.sql`:

  - `CreateLeaveProposal` (`:one`) — inserts with `status` defaulting to `proposed`.
  - `GetLeaveProposal` (`:one`) — by id.
  - `ListLeaveProposalsByStatus` (`:many`) — ordered by `start_date, created_at`; empty status means "all".
  - `ListLeaveProposalsInRange` (`:many`) — overlap test: `start_date <= @end_date AND end_date >= @start_date`, plus the same status filter and ordering.
  - `TransitionLeaveProposal` (`:one`) — `UPDATE leave_proposals SET status=@to_status, decided_by=@decided_by, decided_at=@decided_at, denial_reason=@denial_reason WHERE id=@id AND status=@from_status`; return `sql.ErrNoRows` when the `WHERE` does not match (the wrapper maps it to `ErrLeaveProposalStateConflict`).
  - `HasOverlappingLeaveProposal` (`:one`) — the overlap test for a member, `status = 'proposed'` only.

  Then run: `export PATH=$PATH:$(go env GOPATH)/bin && sqlc generate` — expect the generated `internal/database/sqlc/leave_proposals.sql.go` to appear.

- [ ] **Step 6: Implement `internal/database/leave_proposals.go`** — the model, the status constants, the sentinel errors, and the wrapper methods listed in *Interfaces*. `ApproveLeaveProposal` follows the transaction pattern already in `internal/database/hat_swaps.go`: `db.db.BeginTx(ctx, nil)` → `db.queries.WithTx(tx)` → insert the leave row (reuse the existing `CreateLeaveRecord` sqlc query, now with the `source_proposal_id` column) → update the proposal to `approved` with `decided_by`/`decided_at` → commit. Return `ErrLeaveProposalStateConflict` if the proposal is not `proposed`, `ErrLeaveOverlap` if the member already has leave overlapping the range.

  Convert sqlc's `time.Time` columns to the string forms the model uses (`"2006-01-02"` for dates, RFC3339 for timestamps).

- [ ] **Step 7: Run the tests to verify they pass**

  Run: `go test ./internal/database/ -v`
  Expected: PASS, including the existing leave and migration tests.

- [ ] **Step 8: Commit**

  ```bash
  git add migrations/000032_add_leave_proposals.up.sql migrations/000032_add_leave_proposals.down.sql \
            internal/database/sqlc/schema.sql internal/database/sqlc/queries/leave_proposals.sql \
            internal/database/sqlc/leave_proposals.sql.go internal/database/leave_proposals.go \
            internal/database/leave_proposals_test.go internal/database/models.go
  git commit -m "feat(leave): add leave_proposals table and database layer"
  ```

---

### Task 2: The guidance engine

**Files:**
- Modify: `internal/database/leave.go`, `internal/database/wfh_crud.go`, `internal/database/sqlc/queries/leave_records.sql`, `internal/database/sqlc/queries/wfh_requests.sql`
- Create: `internal/web/leave_guidance.go`
- Test: `internal/web/leave_guidance_test.go`

**Interfaces:**
- Consumes: Task 1's `LeaveProposal`, `ListLeaveProposalsInRange`, `HasOverlappingLeaveProposal`.
- Produces:
  ```go
  // internal/database/leave.go
  func (db *DB) GetLeaveRecordsInRange(ctx context.Context, startDate, endDate string) ([]LeaveRecord, error)
  func (db *DB) HasOverlappingLeave(ctx context.Context, memberID, startDate, endDate string) (bool, error)

  // internal/database/wfh_crud.go
  func (db *DB) GetApprovedWFHRequestsInRange(ctx context.Context, startDate, endDate string) ([]WFHRequest, error)

  // internal/web/leave_guidance.go
  const (
      GuidanceVerdictOK         = "ok"
      GuidanceVerdictWarn       = "warn"
      GuidanceVerdictBelowFloor = "below-floor"
  )

  type DayGuidance struct {
      Date          string // "2006-01-02"
      OnSite        int    // approved reality
      OnSiteAfter   int    // reality minus this proposal
      PendingOthers int    // other members with a pending proposal on this day
      Floor         int
      Verdict       string // GuidanceVerdict*
  }

  type GuidanceInput struct {
      MemberID          string
      StartDate         string // "2006-01-02"
      EndDate           string // "2006-01-02"
      ExcludeProposalID string // the proposal under evaluation is excluded from PendingOthers
  }

  func (h *Handler) buildGuidance(ctx context.Context, in GuidanceInput) ([]DayGuidance, error)
  ```
  `buildGuidance` returns one entry per **business day** in the range (weekends and holidays are skipped) and returns `nil, nil` for an empty or fully non-business range.

- [ ] **Step 1: Write the failing test** — `internal/web/leave_guidance_test.go`, using the web package's existing handler fixture:

  - `TestBuildGuidance_CountsApprovedLeaveAndWFH` — 4 active members, one on approved WFH, one on approved leave; assert `OnSite == 2`.
  - `TestBuildGuidance_FloorComesFromWFHConfig` — assert `Floor == h.wfhService.MinOnsiteCount(len(active))` for the fixture's team size.
  - `TestBuildGuidance_ThisProposalBreaksFloor` — a team where approving one more absence drops below the floor; assert `Verdict == GuidanceVerdictBelowFloor` and `OnSiteAfter == Floor-1`.
  - `TestBuildGuidance_OtherPendingProposalsCauseWarn` — two proposals that each fit but jointly break the floor; assert `Verdict == GuidanceVerdictWarn` and `PendingOthers == 1` (the one under evaluation is excluded).
  - `TestBuildGuidance_SameMemberTwoPendingProposalsCountOnce` → pins Review Focus #2: two pending proposals from the same member on the same day; assert `PendingOthers == 1`.
  - `TestBuildGuidance_SkipsWeekendsAndHolidays` → pins Review Focus #1: a range covering Sat, Sun and a holiday; assert the returned days contain only business days.

- [ ] **Step 2: Run the test to verify it fails**

  Run: `go test ./internal/web/ -run TestBuildGuidance -v`
  Expected: FAIL — compile error, `undefined: buildGuidance`.

- [ ] **Step 3: Add the range queries**

  - `GetLeaveRecordsInRange` — sqlc `GetLeaveRecordsInRange` (`:many`): `start_date <= @end_date AND end_date >= @start_date`, ordered by `start_date`.
  - `HasOverlappingLeave` — sqlc `HasOverlappingLeave` (`:one`): overlap test for a member against `leave_records`.
  - `GetApprovedWFHRequestsInRange` — sqlc `GetApprovedWFHRequestsInRange` (`:many`): `status = 'approved'` and the date inside `[start, end]`.

  Run `sqlc generate` afterwards.

- [ ] **Step 4: Implement `internal/web/leave_guidance.go`**

  `buildGuidance` loads, in this order: active members (`h.db.GetActiveTeamMembers`), leave in range, approved WFH in range, pending proposals in range (`status = 'proposed'`, excluding `ExcludeProposalID`). It then walks the date range day by day, skipping weekends and holidays (`h.holidayLookup`; nil lookup means no holidays), and for each business day computes:

  - `onSite` = active − permanentWFH − members on approved leave that day − members on approved WFH that day;
  - `after` = `onSite` − 1 if the evaluated member is on site that day (not already on leave / WFH / permanent WFH), else `onSite`;
  - `pendingOthers` = distinct members (excluding the evaluated member) with a pending proposal covering that day;
  - `floor` = `h.wfhService.MinOnsiteCount(len(activeMembers))`;
  - `verdict` = `below-floor` if `after < floor`; else `warn` if `after - pendingOthers < floor`; else `ok`.

  Keep the function under the cyclomatic-complexity budget of 10 — extract the per-day computation into a helper if needed.

- [ ] **Step 5: Run the tests to verify they pass**

  Run: `go test ./internal/web/ -run TestBuildGuidance -v`
  Expected: PASS.

- [ ] **Step 6: Commit**

  ```bash
  git add internal/database/leave.go internal/database/wfh_crud.go \
            internal/database/sqlc/queries/leave_records.sql internal/database/sqlc/queries/wfh_requests.sql \
            internal/database/sqlc/leave_records.sql.go internal/database/sqlc/wfh_requests.sql.go \
            internal/web/leave_guidance.go internal/web/leave_guidance_test.go
  git commit -m "feat(leave): compute on-site guidance and verdicts per day"
  ```

---

### Task 3: Propose leave, and the impact preview

**Files:**
- Create: `internal/web/leave_proposal_handlers.go`
- Create: `internal/web/templates/leave_impact.html`
- Modify: `internal/web/leave_handlers.go` (the POST branch of `handleLeaveReport` delegates to the new handler), `internal/web/templates/leave_report.html`, `internal/web/handler.go` (`HandlerConfig.LeavePlanningMonths`), `internal/web/routes.go`
- Modify: `internal/web/leave_handlers_test.go` (three safety-net tests post a hardcoded past `start_date`), `internal/e2e/leave_test.go`
- Test: `internal/web/leave_proposal_handlers_test.go`

**Interfaces:**
- Consumes: Task 1's `CreateLeaveProposal`, `HasOverlappingLeaveProposal`; Task 2's `buildGuidance`.
- Produces:
  ```go
  // internal/web/handler.go
  type HandlerConfig struct {
      // ... existing fields ...
      // LeavePlanningMonths is how far ahead leave may be proposed.
      // Zero means "read LEAVE_PLANNING_MONTHS (default 12)".
      LeavePlanningMonths int
  }

  // internal/web/leave_proposal_handlers.go
  func (h *Handler) handleLeaveProposalCreate(w http.ResponseWriter, r *http.Request)
  func (h *Handler) handleLeaveImpact(w http.ResponseWriter, r *http.Request)
  ```
  Routes: `POST /leave/report` → `handleLeaveProposalCreate`; `GET /leave/impact` → `handleLeaveImpact` (both inside the authenticated group in `internal/web/routes.go`).

- [ ] **Step 1: Write the failing test** — `internal/web/leave_proposal_handlers_test.go`:

  - `TestLeaveProposalCreate_CreatesProposalNotLeave` — POST `/leave/report` with a future `start_date`, `end_date`, `member_id` = another member; assert 303, and that a `leave_proposals` row exists with `status = 'proposed'` and **no** `leave_records` row was created.
  - `TestLeaveProposalCreate_CoercesMemberIDToSelf` — POST with a tampered `member_id`; assert the proposal's `MemberID` is the session's own member id.
  - `TestLeaveProposalCreate_RejectsBackdatedStartForMember` — POST with a past `start_date`; assert 400 and no proposal row created.
  - `TestLeaveProposalCreate_RejectsBeyondHorizon` → pins Review Focus #5: POST with `start_date = today + 12 months` → 303; POST with `today + 12 months + 1 day` → 400.
  - `TestLeaveProposalCreate_RejectsOverlapWithExistingLeave` — the member already has leave over the range; assert 400 and no proposal created.
  - `TestLeaveProposalCreate_MissingSessionIs401` — raw-HTTP request with no session; assert 401 and no proposal row created.
  - `TestLeaveImpactFragment` — GET `/leave/impact?member_id=…&start_date=…&end_date=…`; assert 200 and that the body contains the floor value and the day count.

- [ ] **Step 2: Run the test to verify it fails**

  Run: `go test ./internal/web/ -run 'TestLeaveProposalCreate|TestLeaveImpactFragment' -v`
  Expected: FAIL — compile error, `undefined: handleLeaveProposalCreate`.

- [ ] **Step 3: Add the config**

  Add `LeavePlanningMonths int` to `HandlerConfig`. In `NewHandlerConfig`, when the field is `<= 0`, set it to `envutil.Int("LEAVE_PLANNING_MONTHS", 12)`. The web package may import `internal/envutil` (no cycle).

- [ ] **Step 4: Implement `handleLeaveProposalCreate`**

  Order of operations (AGENTS.md contract):
  1. `auth.GetUserFromContext(ctx)` → missing ⇒ **401**.
  2. Parse the form **after** the session check. Read `member_id`, `start_date`, `end_date`, `leave_type`, `note`.
  3. Resolve the member: non-admin ⇒ coerce `member_id` to `h.resolveMemberID(ctx, user.Email)`; admin ⇒ keep the posted value (verify the member exists).
  4. Validate, in order, each failure ⇒ **400** with the message re-rendered in the form:
     - `start_date` and `end_date` parse as `"2006-01-02"` and `start <= end`;
     - `start_date >= today` for a non-admin (admins may backdate);
     - `start_date <= today.AddDate(0, h.leavePlanningMonths, 0)`;
     - `leave_type` is `database.LeaveTypeLeave` or `LeaveTypeConference`;
     - no overlap with the member's existing leave (`HasOverlappingLeave`) and no overlap with their pending proposals (`HasOverlappingLeaveProposal`).
  5. `h.db.CreateLeaveProposal(...)` with `Status = database.LeaveProposalStatusProposed`.
  6. `SetFlash(w, r, basePath, web.Flash{Kind: FlashKindReportLeaveSubmitted, StartDate: ..., EndDate: ...})` and redirect (303) to `/leave/manage`.

  Note: `handleLeaveReport`'s POST branch delegates here, so `/leave/report` keeps its URL. The sick-leave handler is untouched.

- [ ] **Step 5: Implement `handleLeaveImpact` and the fragment**

  `GET /leave/impact?member_id=&start_date=&end_date=` → parse the three query parameters, call `h.buildGuidance`, and render `internal/web/templates/leave_impact.html` with `h.tmpl.ExecuteTemplate(w, "leave_impact.html", data)`. The fragment renders one row per day: the date, `on site` (before), `on site` (after), the floor, and a verdict cell coloured by verdict. It must not require a member id equal to the caller's — the fragment is advisory, but the member id is coerced to the caller's own member id for non-admins, exactly as the create path does.

- [ ] **Step 6: Wire the form**

  `internal/web/templates/leave_report.html`: keep the existing fields, add an optional `note` field, add a panel that HTMX-loads the impact fragment (`hx-get="/leave/impact"` with the three fields, `hx-trigger="change"`), and keep the `csrf_token` hidden field. For a non-admin the member field stays disabled and resolved to "you" (as today).

- [ ] **Step 7: Fix the existing tests the behaviour change breaks**

  - `internal/web/leave_handlers_test.go` — the three safety-net tests post `start_date=2026-10-01`, which is now in the past: change them to a future date computed from `time.Now()` (e.g. `time.Now().AddDate(0, 1, 0).Format("2006-01-02")`).
  - `internal/e2e/leave_test.go` — `TestLeave_ReportFlow` asserted the reported date appeared on `/leave/manage`; the report now creates a **proposal**. Update it to assert the proposal appears (as a proposal) and that no leave row was created.

- [ ] **Step 8: Run the tests to verify they pass**

  Run: `go test ./internal/web/ ./internal/e2e/ -v`
  Expected: PASS.

- [ ] **Step 9: Commit**

  ```bash
  git add internal/web/leave_proposal_handlers.go internal/web/leave_proposal_handlers_test.go \
            internal/web/templates/leave_impact.html internal/web/templates/leave_report.html \
            internal/web/leave_handlers.go internal/web/leave_handlers_test.go internal/web/routes.go \
            internal/web/handler.go internal/e2e/leave_test.go
  git commit -m "feat(leave): employees propose leave and preview the on-site impact"
  ```

---

### Task 4: The planning board

**Files:**
- Create: `internal/web/leave_planning.go`, `internal/web/templates/leave_planning.html`
- Create: `internal/web/assets/css/matrix.css`
- Modify: `internal/web/templates/dashboard.html` (the inline matrix CSS moves to the partial), `internal/web/routes.go`
- Test: `internal/web/leave_planning_test.go`

**Interfaces:**
- Consumes: Task 2's `buildGuidance`, `DayGuidance`; Task 1's `ListLeaveProposalsInRange`; `h.db.GetLeaveRecordsInRange`, `GetApprovedWFHRequestsInRange`.
- Produces:
  ```go
  // internal/web/leave_planning.go
  const (
      PlanningStateOnSite    = "onsite"
      PlanningStateLeave     = "leave"
      PlanningStateConference = "conference"
      PlanningStateWFH       = "wfh"
      PlanningStateProposed  = "proposed"
  )

  type PlanningCell struct {
      MemberID   string
      MemberName string
      State      string // one of the constants above
      ProposalID string // set when State == PlanningStateProposed
  }

  type PlanningDay struct {
      Date         string
      IsHoliday    bool
      HolidayName  string
      OnSite       int
      PendingCount int
      BelowFloor   bool
      Cells        []PlanningCell
  }

  type PlanningMonth struct {
      Month       string // "2006-01"
      Floor       int
      TotalActive int
      Days        []PlanningDay
  }

  func (h *Handler) buildPlanningMonth(ctx context.Context, month string) (*PlanningMonth, error)
  func (h *Handler) handleLeavePlanning(w http.ResponseWriter, r *http.Request)
  ```
  Route: `GET /leave/planning?month=YYYY-MM` → `handleLeavePlanning`, inside the authenticated group.

- [ ] **Step 1: Write the failing test** — `internal/web/leave_planning_test.go`:

  - `TestBuildPlanningMonth_CellsAndCounts` — one member on approved leave, one with a pending proposal, one on approved WFH; assert the cell states and that `OnSite` reflects approved reality only (the pending proposal does not reduce it).
  - `TestBuildPlanningMonth_MarksBelowFloorDays` — pending proposals that would break the floor; assert `BelowFloor == true` and `PendingCount == 2` on that day.
  - `TestBuildPlanningMonth_StartsAtTodayForCurrentMonth` — the current month starts at today's date; a future month starts on the 1st.
  - `TestHandleLeavePlanning_RequiresAuth` — no session ⇒ redirect to login (the authenticated group's behaviour), not a 200 with the board.

- [ ] **Step 2: Run the test to verify it fails**

  Run: `go test ./internal/web/ -run 'TestBuildPlanningMonth|TestHandleLeavePlanning' -v`
  Expected: FAIL — compile error, `undefined: buildPlanningMonth`.

- [ ] **Step 3: Extract the matrix CSS**

  Move the matrix styling block out of `internal/web/templates/dashboard.html` (the `schedule-matrix-*` rules) into a new static asset `internal/web/assets/css/matrix.css`. The `assets` tree is embedded and served under `/static/` (`internal/web/static.go`), so both pages link it with `<link rel="stylesheet" href="/static/css/matrix.css">` — the same pattern `base.html` uses for `/static/bulma/bulma.min.css`. Delete the inline block from `dashboard.html` so the styling is not defined twice.

  Note: `internal/web/templates.go` embeds only `templates/*.html`, so a `.css` file cannot live under `templates/` — the static asset is the only mechanism that works without changing the embed glob.

- [ ] **Step 4: Implement `buildPlanningMonth`**

  - Resolve the month: the `month` query parameter, else the current month. Reject a month outside `[current month, current month + leavePlanningMonths]` with a 400.
  - Load active members, leave in range, approved WFH in range, pending proposals in range.
  - For each business day in the month (skipping weekends and holidays; the current month starts at today): compute `OnSite`, `PendingCount` (distinct members with a pending proposal), `BelowFloor` (`OnSite - PendingCount < floor`), and the per-member cell state. A member can be in only one state per day; leave wins over WFH wins over proposed.
  - Holiday names come from `h.holidayLookup` (nil ⇒ no holidays).

- [ ] **Step 5: Implement the handler and the template**

  `handleLeavePlanning` builds the month and renders `leave_planning.html` with `h.tmpl.ExecuteTemplate(w, "leave_planning.html", data)`. The template renders: a header with month navigation (`‹ prev | month | next ›`, plus a "today" link), the on-site row with the floor and the `⚠ N pending` marker, one lane per member with one cell per day, and a legend. Weekend columns are absent; holidays are grey and labelled. Reuse the dashboard's existing cell classes.

- [ ] **Step 6: Run the tests to verify they pass**

  Run: `go test ./internal/web/ -v`
  Expected: PASS.

- [ ] **Step 7: Commit**

  ```bash
  git add internal/web/leave_planning.go internal/web/leave_planning_test.go \
            internal/web/templates/leave_planning.html internal/web/assets/css/matrix.css \
            internal/web/templates/dashboard.html internal/web/routes.go
  git commit -m "feat(leave): add the shared leave planning board"
  ```

---

### Task 5: The approval queue, and approve / deny / cancel

**Files:**
- Modify: `internal/web/leave_proposal_handlers.go` (add the queue + decision handlers), `internal/web/routes.go`
- Create: `internal/web/templates/leave_queue.html`
- Modify: `internal/web/templates/leave_management.html` (the caller's own proposals)
- Test: `internal/web/leave_proposal_decisions_test.go`

**Interfaces:**
- Consumes: Task 1's `GetLeaveProposal`, `TransitionLeaveProposal`, `ApproveLeaveProposal`, `HasOverlappingLeave`; Task 2's `buildGuidance`; `h.maintenance.HandleLeaveChange`.
- Produces:
  ```go
  // internal/web/leave_proposal_handlers.go
  func (h *Handler) handleLeaveProposalQueue(w http.ResponseWriter, r *http.Request)
  func (h *Handler) handleLeaveProposalApprove(w http.ResponseWriter, r *http.Request)
  func (h *Handler) handleLeaveProposalDeny(w http.ResponseWriter, r *http.Request)
  func (h *Handler) handleLeaveProposalCancel(w http.ResponseWriter, r *http.Request)
  ```
  Routes (admin group for approve/deny; authenticated group for cancel):
  - `GET /admin/leave/queue` → `handleLeaveProposalQueue`
  - `POST /leave/proposals/{id}/approve` → `handleLeaveProposalApprove`
  - `POST /leave/proposals/{id}/deny` → `handleLeaveProposalDeny`
  - `POST /leave/proposals/{id}/cancel` → `handleLeaveProposalCancel`

  New flash kinds in `internal/web/flash.go`:
  ```go
  FlashKindLeaveProposalApproved FlashKind = "leave_proposal_approved"
  FlashKindLeaveProposalDenied   FlashKind = "leave_proposal_denied"
  FlashKindLeaveProposalCancelled FlashKind = "leave_proposal_cancelled"
  ```

- [ ] **Step 1: Write the failing test** — `internal/web/leave_proposal_decisions_test.go`:

  - `TestApproveLeaveProposal_CreatesLeaveAndMarksApproved` — POST approve as admin; assert 303, the proposal is `approved`, a leave row exists with the same dates, and `DecidedBy` is the admin's user id.
  - `TestApproveLeaveProposal_AssignsCoverForNearDates` — approve leave starting tomorrow; assert a cover assignment exists for that date (the existing engine path still runs).
  - `TestApproveLeaveProposal_FarFutureLeaveCreatesNoCoverRows` — approve leave 6 months out; assert **no** `rota_assignments` rows for those dates and that the cover-rotation state did not move. (The far-future cover is assigned later by the normal schedule generation — no new code.)
  - `TestApproveLeaveProposal_NonAdminIs403` — raw-HTTP POST with a non-admin session; assert 403 and the proposal is still `proposed`.
  - `TestApproveLeaveProposal_MissingSessionIs401` — raw-HTTP POST with no session; assert 401 and the proposal is still `proposed`.
  - `TestApproveLeaveProposal_AlreadyDecidedIs409` — approve twice; the second POST asserts 409 and the leave count did not change.
  - `TestApproveLeaveProposal_OverlappingLeaveIs409` — the member already has leave over the range; assert 409 and no new leave row.
  - `TestDenyLeaveProposal_StoresReason` — POST deny with `denial_reason`; assert the proposal is `denied`, `DenialReason` matches, and no leave row was created.
  - `TestCancelLeaveProposal_NonOwnerIs403` — a member cancelling another member's proposal; raw-HTTP; assert 403 and the proposal is still `proposed`.
  - `TestCancelLeaveProposal_OwnerSucceeds` — the proposer cancels their own `proposed` row; assert 303 and the status is `cancelled`.
  - `TestLeaveManagementPage_ListsOwnProposals` — GET `/leave/manage`; assert the page shows the caller's own pending proposal with a cancel button, and does **not** show another member's pending proposal.

- [ ] **Step 2: Run the test to verify it fails**

  Run: `go test ./internal/web/ -run 'TestApproveLeaveProposal|TestDenyLeaveProposal|TestCancelLeaveProposal' -v`
  Expected: FAIL — compile error, `undefined: handleLeaveProposalApprove`.

- [ ] **Step 3: Implement the queue**

  `handleLeaveProposalQueue`: admin-only (the route sits in the admin group, and the handler re-checks with `auth.IsAdminSession`). Load `proposed` proposals sorted by `start_date`, build the guidance for each (`buildGuidance` with `ExcludeProposalID` set to that proposal), and render `leave_queue.html`: one block per proposal with the member's name, the dates, the type, the note, "starts in N days", the impact strip (the same markup as the impact fragment — share it via a template partial), and the approve / deny buttons (both POST forms with the `csrf_token` hidden field; the deny form has an optional `denial_reason` input).

- [ ] **Step 4: Implement the decision handlers**

  All three share this shape:
  1. missing session ⇒ **401**;
  2. load the proposal by the `{id}` route parameter ⇒ unknown ⇒ **404**;
  3. check the role/ownership **on the loaded row, before parsing the form body** ⇒ **403**;
  4. for approve: the proposal must be `proposed` ⇒ **409**; then `HasOverlappingLeave` ⇒ **409**; then `h.db.ApproveLeaveProposal(ctx, proposalID, adminUserID)` (one transaction);
  5. after the transaction: `h.maintenance.HandleLeaveChange(ctx, leaveID)` — this is the existing cover-assignment path, unchanged;
  6. flash + redirect (303) to `/admin/leave/queue`.

  For deny: `TransitionLeaveProposal(ctx, id, proposed, denied, adminUserID, reason)`. For cancel: `TransitionLeaveProposal(ctx, id, proposed, cancelled, actorUserID, "")` — the owner or an admin may cancel, and only while `proposed`.

- [ ] **Step 5: Extend `/leave/manage` with the caller's own proposals**

  `internal/web/templates/leave_management.html` lists leave records today. Add a section for the caller's own **proposals** (status `proposed`), each with the dates, the type, the note, and a cancel button that POSTs to `/leave/proposals/{id}/cancel`. A member sees only their own proposals; an admin additionally sees everyone's. The page must keep its current leave-record table unchanged.

- [ ] **Step 6: Run the tests to verify they pass**

  Run: `go test ./internal/web/ -v`
  Expected: PASS.

- [ ] **Step 7: Commit**

  ```bash
  git add internal/web/leave_proposal_handlers.go internal/web/leave_proposal_decisions_test.go \
            internal/web/templates/leave_queue.html internal/web/templates/leave_impact.html \
            internal/web/templates/leave_management.html internal/web/routes.go internal/web/flash.go
  git commit -m "feat(leave): admin approves or denies leave proposals"
  ```

---

### Task 6: Auto-withdraw the WFH that conflicts with an approved leave

**Files:**
- Modify: `internal/wfh/service.go`, `internal/database/wfh_crud.go`, `internal/database/sqlc/queries/wfh_requests.sql`
- Modify: `internal/web/leave_proposal_handlers.go` (call it from the approve handler)
- Test: `internal/wfh/service_leave_conflict_test.go`, `internal/web/leave_proposal_decisions_test.go` (one integration case)

**Interfaces:**
- Consumes: Task 5's approve handler; `wfh.Cohort`, `wfh.Service.MinOnsiteCount`, `db.WithdrawWFHRequest`.
- Produces:
  ```go
  // internal/wfh/service.go
  // WithdrawWFHConflictingWithLeave withdraws the WFH rows that conflict with an
  // approved leave: the leavee's own WFH on those days first, then — LIFO by
  // settled_at — other members' approved WFH until the on-site floor holds.
  // Only days >= today are touched (Service.CanWithdraw). Returns the withdrawn rows.
  func (s *Service) WithdrawWFHConflictingWithLeave(ctx context.Context, leave database.LeaveRecord, actorUserID, actorName string) ([]database.WFHRequest, error)

  // internal/database/wfh_crud.go
  func (db *DB) GetApprovedWFHRequestsByDateOrderedBySettled(ctx context.Context, date string) ([]WFHRequest, error)
  ```

- [ ] **Step 1: Write the failing test** — `internal/wfh/service_leave_conflict_test.go`:

  - `TestWithdrawWFHConflictingWithLeave_WithdrawsLeaveesOwnWFH` → pins Review Focus #4: the leavee has an approved WFH row on the leave date; after the call, that row's status is `withdrawn`.
  - `TestWithdrawWFHConflictingWithLeave_WithdrawsOthersWFHLIFOUntilFloorHolds` — two members have approved WFH on the day; approving a leave breaks the floor by one; assert exactly one row was withdrawn, and it is the one with the **later** `settled_at`.
  - `TestWithdrawWFHConflictingWithLeave_LeavesDayShortWhenNothingToWithdraw` — no approved WFH on the day; assert no error and no withdrawals.
  - `TestWithdrawWFHConflictingWithLeave_SkipsPastDates` — a leave covering yesterday; assert yesterday's WFH row is untouched.
  - `TestWithdrawWFHConflictingWithLeave_NotifiesTheAffectedMember` — assert the notifier received a `WFHStateChanged` event for the withdrawn row.

- [ ] **Step 2: Run the test to verify it fails**

  Run: `go test ./internal/wfh/ -run TestWithdrawWFHConflictingWithLeave -v`
  Expected: FAIL — compile error, `undefined: WithdrawWFHConflictingWithLeave`.

- [ ] **Step 3: Add the query**

  sqlc `GetApprovedWFHRequestsByDateOrderedBySettled` (`:many`): `status = 'approved' AND date = @date ORDER BY settled_at DESC`. Run `sqlc generate`.

- [ ] **Step 4: Implement `WithdrawWFHConflictingWithLeave`**

  For each date in `[leave.StartDate, leave.EndDate]` that is not before today:
  1. withdraw the leavee's own approved WFH row on that date (`db.WithdrawWFHRequest(ctx, rowID, actorUserID)` + the `WFHStateChanged` notification, with a reason naming the approved leave);
  2. build the cohort for the date (`s.NewCohort(ctx, dateStr)`), compute `capacity = len(cohort.All) - s.MinOnsiteCount(len(cohort.All))`, `slotsUsed = cohort.SlotsUsed()`, `excess = slotsUsed - capacity`;
  3. while `excess > 0` and approved WFH rows remain on the date: take the row with the latest `settled_at` (the query is already ordered that way), withdraw it with the notification, decrement `excess`.

  The withdrawal must use the same primitives the admin withdraw handler uses, so the quota, the audit trail (`withdrawn_by`, `withdrawn_at`) and the notification behave identically.

- [ ] **Step 5: Wire it into the approve handler**

  In `handleLeaveProposalApprove`, after `HandleLeaveChange` and before the flash: load the created leave (`h.db.GetLeaveByID`) and call `h.wfhService.WithdrawWFHConflictingWithLeave(ctx, leave, adminUserID, adminName)`. A withdrawal failure must not roll back the approval — log it and continue (the approval stands; the guidance already told the admin the day was short).

- [ ] **Step 6: Run the tests to verify they pass**

  Run: `go test ./internal/wfh/ ./internal/web/ -v`
  Expected: PASS.

- [ ] **Step 7: Commit**

  ```bash
  git add internal/wfh/service.go internal/wfh/service_leave_conflict_test.go \
            internal/database/wfh_crud.go internal/database/sqlc/queries/wfh_requests.sql \
            internal/database/sqlc/wfh_requests.sql.go internal/web/leave_proposal_handlers.go \
            internal/web/leave_proposal_decisions_test.go
  git commit -m "feat(leave): withdraw the WFH that conflicts with an approved leave"
  ```

---

### Task 7: Notify the proposer

**Files:**
- Modify: `internal/notify/events.go`, `internal/notify/notify.go`, `internal/notify/channel_notifier.go`, `internal/notify/renderer.go`
- Create: `internal/notify/templates/leave_approved.subject.tmpl`, `internal/notify/templates/leave_approved.body.tmpl`, `internal/notify/templates/leave_denied.subject.tmpl`, `internal/notify/templates/leave_denied.body.tmpl`
- Modify: `internal/web/leave_proposal_handlers.go` (fire the events), `internal/web/handler.go` (`notifyNoop` gains the two methods)
- Test: `internal/notify/renderer_test.go` (the package's existing renderer test file)

**Interfaces:**
- Consumes: Task 5's approve/deny handlers.
- Produces:
  ```go
  // internal/notify/events.go
  const (
      EventLeaveApproved = "leave.approved"
      EventLeaveDenied   = "leave.denied"
  )

  type LeaveEvent struct {
      RequestID    string
      ProposerID   string // team_members.id of the proposer — the notifier resolves the recipient by id
      ProposerName string
      ActorName    string
      StartDate    string
      EndDate      string
      DenialReason string
  }

  // internal/notify/notify.go — added to the Notifier interface
  LeaveApproved(ctx context.Context, e LeaveEvent)
  LeaveDenied(ctx context.Context, e LeaveEvent)
  ```
  Every implementer of `notify.Notifier` gains the two methods: `notify.LogNotifier`
  (`internal/notify/notify.go`), `notify.ChannelNotifier` (`internal/notify/channel_notifier.go` —
  enqueue to the proposer: `n.enqueue(ctx, EventLeaveApproved, e, []recipientRef{{id: e.ProposerID, name: e.ProposerName}})`),
  `web.notifyNoop` (`internal/web/handler.go`), and the test doubles in
  `internal/wfh/service_test.go` (`recordingNotifier`), `internal/web/handler_config_test.go`
  (`configTestNotifier`) and `internal/web/swap_handlers_test.go` (`fakeNotifier`).
  `internal/api/server.go`'s `rotaCoverAdapter` implements `rota.CoverNotifier`, not
  `notify.Notifier` — it needs no change.

- [ ] **Step 1: Write the failing test** — in `internal/notify`'s renderer test file:

  - `TestRenderer_LeaveApproved` — render `LeaveApproved` for a payload; assert the subject mentions the proposer and the body contains the date range.
  - `TestRenderer_LeaveDenied` — assert the body contains the denial reason.

- [ ] **Step 2: Run the test to verify it fails**

  Run: `go test ./internal/notify/ -run 'TestRenderer_Leave' -v`
  Expected: FAIL — compile error, `undefined: LeaveEvent`.

- [ ] **Step 3: Implement the events**

  Add `LeaveEvent` and the two kind constants to `internal/notify/events.go`; add `LeaveApproved` / `LeaveDenied` to the `Notifier` interface and to `LogNotifier` in `internal/notify/notify.go` (mirror `CoverAssigned`'s shape).

- [ ] **Step 4: Implement the renderer support**

  In `internal/notify/renderer.go`: add the two kinds to the `[]string{...}` list in `newRenderer`; add `ProposerName` to the shared `data` struct (reuse the existing `ActorName`, `StartDate`, `EndDate` and `Reason` fields — `Reason` carries the denial reason); add a `case LeaveEvent:` to `toData` mapping `DenialReason` → `data.Reason`.

- [ ] **Step 5: Write the templates**

  Four files under `internal/notify/templates/`, following the existing `<kind>.subject.tmpl` / `<kind>.body.tmpl` naming and the existing template vocabulary (`.BaseURL`, `.UnsubscribeURL`, `.RecipientMember`). The body states what was decided, for which dates, and links to `/leave/manage`.

- [ ] **Step 6: Fire the events and update the implementers**

  In the approve handler: `h.notifierOrNil().LeaveApproved(ctx, notify.LeaveEvent{...})` with `ProposerID` set to the proposal's member id. In the deny handler: `LeaveDenied` with the reason. Add the two methods to `web.notifyNoop` and to every test double that implements `notify.Notifier`.

- [ ] **Step 7: Run the tests to verify they pass**

  Run: `go test ./internal/notify/ ./internal/web/ ./internal/wfh/ -v`
  Expected: PASS.

- [ ] **Step 8: Commit**

  ```bash
  git add internal/notify/events.go internal/notify/notify.go internal/notify/renderer.go \
            internal/notify/templates/leave_approved.subject.tmpl internal/notify/templates/leave_approved.body.tmpl \
            internal/notify/templates/leave_denied.subject.tmpl internal/notify/templates/leave_denied.body.tmpl \
            internal/web/leave_proposal_handlers.go internal/web/handler.go
  git commit -m "feat(leave): notify the proposer when a leave is approved or denied"
  ```

---

### Task 8: The API creates proposals, and coerces `member_id`

**Files:**
- Modify: `internal/api/handlers_leave.go`
- Modify: `internal/api/security_http_integration_test.go`
- Test: `internal/api/handlers_leave_test.go` (or the API's existing leave test file)

**Interfaces:**
- Consumes: Task 1's `CreateLeaveProposal`, `HasOverlappingLeaveProposal`; Task 2's `buildGuidance` is **not** used by the API (the API returns the proposal, not the guidance).
- Produces: the API response changes from "leave reported and covers assigned" to "proposal submitted".

- [ ] **Step 1: Write the failing test**:

  - `TestReportLeave_CreatesProposalNotLeave` — POST `/api/v1/leave`; assert the response reports a `proposal_id` and `status: "proposed"`, and that **no** leave row exists.
  - `TestReportLeave_CoercesMemberIDToCaller` — POST with another member's `member_id`; assert the created proposal's member is the caller's own member.
  - `TestReportLeave_AdminMayProposeForAnotherMember` — POST as an admin with another member's id; assert the proposal is for that member.

- [ ] **Step 2: Run the test to verify it fails**

  Run: `go test ./internal/api/ -run TestReportLeave -v`
  Expected: FAIL — the current handler creates leave, so the assertions fail.

- [ ] **Step 3: Implement the handler change**

  In `handleReportLeave`: resolve the caller's member id (the same helper `internal/api/handlers_wfh.go` and `handlers_swaps.go` use). For a non-admin, ignore the posted `member_id` and use the caller's own member id. Validate the dates and the horizon the same way the web handler does (reject with 400), reject an overlap (409), then `s.db.CreateLeaveProposal(...)` and return the proposal id and status in the response. The `Covers` field in the response is removed (a proposal has no covers yet) — this is the documented breaking change.

- [ ] **Step 4: Update the security integration spec**

  In `internal/api/security_http_integration_test.go`, the `report-leave` spec asserted that the endpoint created leave; update it to assert that it creates a proposal and that a tampered `member_id` is coerced to the caller.

- [ ] **Step 5: Run the tests to verify they pass**

  Run: `go test ./internal/api/ -v`
  Expected: PASS.

- [ ] **Step 6: Commit**

  ```bash
  git add internal/api/handlers_leave.go internal/api/handlers_leave_test.go \
            internal/api/security_http_integration_test.go
  git commit -m "feat(api): the leave endpoint creates proposals and coerces member_id"
  ```

---

### Task 9: Documentation

**Files:**
- Modify: `README.md`, `internal/web/templates/help.html`, `CONSOLIDATED_REFERENCE.md`
- Create: `docs/LEAVE_PROPOSALS.md`

- [ ] **Step 1: `README.md`** — add a "Leave proposals" bullet to the Features list and a row for `LEAVE_PLANNING_MONTHS` (default `12`) in the env-var table.

  Verify: `grep -n "LEAVE_PLANNING_MONTHS" README.md` returns the row.

- [ ] **Step 2: `internal/web/templates/help.html`** — add a "Leave proposals" section: what a proposal is, that an admin approves it, that the guidance is advisory, what the board colours mean, and the `LEAVE_PLANNING_MONTHS` row in the config table.

  Verify: `grep -n "LEAVE_PLANNING_MONTHS" internal/web/templates/help.html` returns a row.

- [ ] **Step 3: `CONSOLIDATED_REFERENCE.md`** — add the new endpoints (`GET /leave/planning`, `GET /leave/impact`, `GET /admin/leave/queue`, `POST /leave/proposals/{id}/approve|deny|cancel`) with method, path and auth, and record the API change: `POST /api/v1/leave` now returns a proposal and no longer assigns covers.

- [ ] **Step 4: `docs/LEAVE_PROPOSALS.md`** — the feature reference: the schema and lifecycle, the guidance formula and verdict meanings, the cover behaviour for near and far dates, the auto-withdraw rule, the ops queries ("which proposals are still undecided?", "which days are below the floor?"), and the config.

- [ ] **Step 5: Verify and commit**

  ```bash
  grep -rn "docs/LEAVE_PROPOSALS.md" README.md
  go test ./... && golangci-lint run && gofumpt -l .
  git add README.md internal/web/templates/help.html CONSOLIDATED_REFERENCE.md docs/LEAVE_PROPOSALS.md
  git commit -m "docs: describe the leave proposal flow"
  ```

---

## Final verification (before the branch is merged)

- [ ] `go test ./... -v` — all green, including the existing rota, WFH and calendar suites (the proposal work must not have moved the existing behaviour).
- [ ] `golangci-lint run` — zero issues.
- [ ] `gofumpt -l .` — no output.
- [ ] `go test -race ./internal/web/ ./internal/wfh/ ./internal/database/` — no races (the queue and the board read the same tables concurrently).
- [ ] Manual smoke test in `--development` mode: propose leave as a member, see it on the board, approve it as the admin, see the cover appear in the rota, and see the proposer's flash and email.
