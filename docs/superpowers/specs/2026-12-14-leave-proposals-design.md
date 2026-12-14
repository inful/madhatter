# Leave proposals — design

Status: draft for approval · Repo: `madhatter` (support rota, Go + HTMX + SQLite)

## Intent

Today leave is a fact, not a request: anyone reports leave at `/leave/report`, the row is
written, the rota engine assigns a cover, and the day is gone. Nobody approves anything.
Planning a holiday months ahead happens in a GitLab issue with a hand-edited Gantt chart,
which is cumbersome and invisible to the rota.

We want: **every employee proposes their own leave**, an **admin approves or denies**, and
everyone can **see how the proposals land on who is on site** — with the decision made easier
by visual guidance instead of guesswork.

## Goals

- Anyone can propose leave for a date range up to a configurable horizon (default 12 months).
- An admin approves or denies. Nothing is auto-approved — every proposal waits for a human.
- Every employee sees every other employee's proposals, including pending ones.
- The admin decides with guidance: per-day on-site headcount before/after, against the
  on-site floor. The guidance is **advisory** — a below-floor proposal can still be approved.
- The proposer sees the same impact before submitting, so they can pick kinder dates.
- Approved leave keeps working exactly as it does today: the rota engine finds a cover.
- When an approval would break the on-site floor, the conflicting WFH day is **withdrawn
  automatically** — the floor is kept, and the person whose WFH was withdrawn is told.

## Non-goals

- Auto-approval of any kind (including short-notice leave inside the rota window).
- Deadline windows / "decide by" tables (the queue's ordering and the "starts in N days"
  marker are the whole mechanism).
- Half-days, hours, or multi-person leave in one proposal.
- Quota tracking per person (the WFH feature already does quota).
- Year-at-a-glance (12 mini-months side by side). The board is month-at-a-time.
- Drag-and-drop editing on the board.
- Changing the ICS/calendar feeds in v1: proposed leave is not exported, only approved leave
  (exactly as today). Trivial to add later as `STATUS:TENTATIVE`.
- A "no cover available" repair path (see *Cover assignment* — the gap is pre-existing).

## Anti-goals

- No proposal may create an on-site shortage **without an admin having seen it**. The
  guidance must be impossible to miss on the approval screen.
- No bypass of the approval gate. The internal API is included in the gate; the admin CLI
  and the sick-leave flow are explicitly out of it.
- No change to the rota's existing cover-assignment semantics. The proposal flow must reuse
  the paths that already exist rather than add a parallel writer.

## Constraints found in the code

- `wfh.Cohort` counts a member as on-leave from **any** `leave_records` row, **regardless of
  status**. Putting proposals in that table would silently shrink the headcount the WFH
  picker uses and cause unrelated WFH auto-denials. → Proposals live in their own table.
- `Engine.AssignCoversForLeave` walks every day of the leave range, writes
  `rota_assignments` rows, and advances the **global** cover-rotation state
  (`cover_rotation_state`). It is not date-scoped, and `createCoverAssignment` **re-points**
  an existing cover row to a different member. A sweep that re-ran it over already-covered
  days could therefore change who is covering days that are already settled.
- `Engine.ensureOriginalAssignment` returns `errMemberNotScheduled` when the date has no
  rota assignment yet — so for a date outside the generated 14-day schedule window the
  engine already assigns **no** cover and does not move the rotation state.
- `Engine.processDate` (the schedule generator's per-date path) reads `GetLeaveByDate` and
  calls `determineCoveringMember`, which picks a cover whenever the R1-selected member is on
  leave that day. **A date that enters the 14-day window therefore gets its cover assigned
  by the normal schedule generation** — no extra sweep is needed.
- `EnsureSchedule` is not a daily job: it runs on dashboard page loads and team changes.
- There is **no overlap validation** on leave today (only sick leave has a duplicate check).
- The on-site floor already exists: `WFH_MIN_ONSITE_PERCENTAGE` (default 50) and
  `WFH_MIN_ONSITE_ABSOLUTE` (default 1), combined by `wfh.Service.MinOnsiteCount`. It is
  applied to WFH settlement today, not to leave.
- The dashboard matrix (`internal/web/dashboard_matrix.go`) is already "rows = people,
  columns = days" and is hardwired to the next two weeks. Its CSS lives inline in
  `dashboard.html` (~300 lines) and must be extracted to be shared.
- `DeleteExpiredLeaveRecords` hard-deletes leave rows whose `end_date` is in the past, every
  day. Past days therefore have no leave data to show.

## Approaches considered

**A. One table, status lifecycle.** `leave_records` gains `proposed/approved/denied/cancelled`.
Cheapest to query, but every status consumer changes (`IsLeaveActive`, dashboard, calendar
template, `leave_management.html`), old rows need a backfill, and the `Cohort` leave query
must be rewritten to filter status or WFH settlement breaks.

**B. Separate `leave_proposals` table; `leave_records` untouched. ← chosen**
A proposal is intent; approval materialises it into a real leave row through *today's* code
path (`CreateLeaveRecord` → `HandleLeaveChange`). The engine, the WFH picker, the calendar
and the sick-leave flow are untouched. The board merges two sources (pending proposals +
real leave). Costs one new table and one merge in the board builder.

**C. No lifecycle — board only.** Keep today's statuses, add the board and the guidance.
Smallest diff, but there is no pending state and nothing to approve: the ask is not met.

### Why B

The approval handler becomes literally the same call today's report handler makes. The
risky code (engine, WFH settlement, calendar presence) does not change shape. Withdrawal is
a row update. The cost is two rows per approved leave (archived proposal + live leave),
which the board merges.

## The design

### Data model — migration `000032` (next free slot; `000031` is taken)

```sql
CREATE TABLE IF NOT EXISTS leave_proposals (
    id            TEXT PRIMARY KEY,
    member_id     TEXT NOT NULL,
    start_date    DATE NOT NULL,
    end_date      DATE NOT NULL,
    leave_type    TEXT NOT NULL DEFAULT 'leave' CHECK (leave_type IN ('leave','conference')),
    status        TEXT NOT NULL DEFAULT 'proposed'
                  CHECK (status IN ('proposed','approved','denied','cancelled')),
    decided_by    TEXT REFERENCES users(id) ON DELETE SET NULL,
    decided_at    DATETIME,
    denial_reason TEXT,
    created_at    DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (member_id) REFERENCES team_members(id) ON DELETE CASCADE,
    CHECK (end_date >= start_date)
);
CREATE INDEX IF NOT EXISTS idx_leave_proposals_status_date ON leave_proposals(status, start_date);
CREATE INDEX IF NOT EXISTS idx_leave_proposals_member      ON leave_proposals(member_id, start_date);

-- Traceability: the leave row remembers which proposal created it.
ALTER TABLE leave_records ADD COLUMN source_proposal_id TEXT
    REFERENCES leave_proposals(id) ON DELETE SET NULL;
```

The down migration drops the column first (`ALTER TABLE leave_records DROP COLUMN
source_proposal_id` — the pattern `000021` already uses), then the table
(`DROP TABLE IF EXISTS leave_proposals`). Dropping the column before the table matters:
the FK points from `leave_records` to `leave_proposals`, and `leave_records` is not
rebuilt. If `DROP COLUMN` turns out to be unavailable in the embedded SQLite build, fall
back to the table-rebuild recipe used by `000002`.

`internal/database/sqlc/schema.sql` is updated to match and `sqlc generate` runs in the
same commit.

### Lifecycle

```
                     admin approve
   proposed ──────────────────────────> approved ──(materialise)──> leave_records row
      │                                      │                      (status pending → assigned)
      │  admin deny (+reason)                │
      ├──────────────────────────────> denied │
      │  owner/admin withdraw                 │
      └──────────────────────────────> cancelled
```

- The proposal row is the audit trail. It is **not** deleted on approval.
- Materialisation = `CreateLeaveRecord(member, start, end, type)` +
  `leave_records.source_proposal_id = proposal.id`, then `maintenance.HandleLeaveChange`.
- The proposal row and the leave row are written in one transaction; `HandleLeaveChange`
  runs after the commit.
- The transaction follows the existing pattern in `internal/database/hat_swaps.go`:
  `db.BeginTx` → `db.queries.WithTx(tx)` → commit.
- `CreateLeaveRecord` gains a sibling that also sets `source_proposal_id` (the sqlc insert
  gains the column); the existing four-argument signature keeps working for the sick-leave
  and CLI paths.

### Decision rules (advisory guidance)

For a date `d` in the proposal range:

```
onSite(d)     = activeMembers − permanentWFH − approvedLeave(d) − approvedWFH(d)
floor          = max(WFH_MIN_ONSITE_ABSOLUTE, ceil(activeMembers × WFH_MIN_ONSITE_PERCENTAGE / 100))
absent(d)      = the proposer is on site that day (not already on leave / WFH / permanent WFH)
afterThis(d)   = onSite(d) − (absent(d) ? 1 : 0)
pendingOther(d)= distinct OTHER members with a pending proposal covering d
afterAll(d)    = afterThis(d) − pendingOther(d)
```

Verdict per day:

| condition | verdict |
|---|---|
| `afterThis ≥ floor` and `afterAll ≥ floor` | ok |
| `afterThis ≥ floor` and `afterAll < floor` | amber — "N other pending proposals also affect this day" |
| `afterThis < floor` | red — this proposal alone breaks the floor |

The guidance is **aggregate-aware**: two proposals that each pass the floor can collectively
break it, and the admin must see that. A member with two pending proposals on the same day
counts once. A member already absent that day does not reduce the count twice.

Guidance never blocks: the approve handler records the decision and materialises the leave
regardless of the verdict. The verdict is shown on the approval screen and on the board.

### The board — `GET /leave/planning?month=YYYY-MM`

All authenticated users. Month at a time, navigable across the horizon.

```
December 2026              ‹  Nov  |  Dec 2026  |  Jan  ›   [today]
            1  2  3  4  5  6  7  8  …  24 25 26 27 28 29 30 31
on site     ·  ·  ·  ·  ·  ·  ·  ·     4  3  3  3  4  4  4  3   floor 2
Anna       ·  ·  ·  ·  ·  ·  ·  ·     ▨  ▨  ▨  ▨  ▨  ▨  ▨  ▨    ▨ proposed
Ben        ·  ·  ·  ·  ·  ·  ·  ·     ·  ·  ·  ·  ·  ·  ·  ·
```

- Columns: business days only (weekends are not columns), holidays greyed and labelled.
- Cell states: on-site (default), approved leave, conference, approved WFH, **proposed**
  (hatched), holiday.
- The **on-site row counts approved reality only**. A pending proposal does not shrink it.
- The on-site row carries a `⚠ N pending` marker on days where pending proposals *would*
  push the count below the floor. That is the advisory signal for everyone.
- **The board starts at today.** The current month renders from today onward; future months
  render the whole month; past months are not navigable. (Past leave rows are hard-deleted
  by the daily purge, so rendering them would show "everyone on site" for days that were not.)
- The dashboard's matrix CSS is extracted from `dashboard.html` into a shared partial
  (`templates/partials/matrix.css`) and included by both pages — ~300 lines moved once
  rather than duplicated.

### The approval queue — `GET /admin/leave/queue` (admin only)

Proposals with status `proposed`, sorted by `start_date`. Each row carries its impact
strip, the proposer's dates, age, and "starts in N days":

```
Anna Müller — 24–31 Dec (leave) · starts in 11 days
   day     Mon24 Tue25 Wed26 Thu27 Fri28 Mon29 Tue30 Wed31
   on site    4     3     3     3     4     4     4     3
   floor      2     2     2     2     2     2     2     2
             ok    ok    ok    ok    ok    ok    ok    ok
   [approve]  [deny…]
```

Below-floor days are red with the shortfall (`on site 1 / floor 2`); amber days note the
other pending proposals.

### The proposal form — `GET/POST /leave/report`

Same URL as today (bookmarks keep working), new behaviour: it creates a **proposal**.

- Members propose for themselves only; the `member_id` field is coerced to the session's
  own member id (AGENTS.md security contract, create-with-owner).
- Admins may propose on another member's behalf, and may propose a range that has already
  started (backfilling a missed absence).
- Validation:
  - `start <= end`, both valid dates;
  - `start >= today` **for members** (admins may backdate);
  - `start <= today + LEAVE_PLANNING_MONTHS` for everyone;
  - no overlap with that member's existing leave or pending proposals.
- Live impact preview: an HTMX fragment `GET /leave/impact?member_id=&start_date=&end_date=`
  renders the same impact strip for the dates currently in the form, so the proposer sees
  the consequence before submitting.

### Approval / denial / withdrawal handlers

- `POST /leave/proposals/{id}/approve` (admin)
- `POST /leave/proposals/{id}/deny` (admin, optional `denial_reason`)
- `POST /leave/proposals/{id}/cancel` (owner or admin, only while `proposed`)

All three follow the AGENTS.md contract: 401 when the session is missing, ownership/role
checked on the **loaded row** before the form body is parsed, 403 for a non-admin approving
or a non-owner cancelling. Each gets a form-body test **and** a raw-HTTP safety-net test.

The approve handler: load proposal → admin check → status must be `proposed` (409
otherwise) → overlap check (409) → transaction (create leave + mark proposal approved) →
`HandleLeaveChange` → notify → redirect to the queue with a flash.

Failure statuses (the handler renders the error into the page it came from — the queue or
the form — with that status, and the row is left untouched):

| condition | status |
|---|---|
| no session | 401 |
| wrong role / not the owner | 403 |
| invalid dates, backdated member request, beyond the horizon | 400 |
| already decided, or overlaps existing leave | 409 |

### Cover assignment

**No new writer, no sweep.** Approval calls `maintenance.HandleLeaveChange` exactly as
today's report handler does:

- Dates **inside** the generated 14-day window: `AssignCoversForLeave` assigns the cover
  immediately, as it does today.
- Dates **outside** it: `ensureOriginalAssignment` returns `errMemberNotScheduled`, so no
  cover row is written and the cover-rotation state is not moved.
- Those far-future dates get their cover when they first enter the window: the normal
  schedule generation (`GenerateMissingDays` → `processDate` → `determineCoveringMember`)
  creates the assignment and picks a cover, because the leave row already exists.

A sweep was considered and rejected: `AssignCoversForLeave` re-points an existing cover
row to a different member, so re-running it over days that are already covered could
change who is covering settled days.

Known gap, pre-existing and unchanged by this feature: if no cover is available when a
date's assignment is generated (every other member on leave), the original member stays on
the assignment and the schedule surfaces it as "this person was supposed to be on rota but
no one could cover". Fixing that is a separate piece of work.

### Auto-withdraw of conflicting WFH

Approval keeps the floor, not just reports it. When a leave is approved, the WFH rows that
now conflict with it are withdrawn **in the same approval**, and the people who lose the day
are notified.

Order of operations in the approve handler:

1. transaction: create the leave row + mark the proposal `approved`;
2. `HandleLeaveChange` → cover assignment;
3. auto-withdraw;
4. notify the proposer.

Step 3, for each date `d` in the leave range where `d >= today` (a past WFH day cannot be
withdrawn — `Service.CanWithdraw`):

```
a. Withdraw the leavee's OWN approved WFH row on d.
   They are on leave; they cannot be WFH. This also frees their quota slot.

b. Recompute the day:
     totalActive = len(cohort.All)
     floor       = MinOnsiteCount(totalActive)
     capacity    = totalActive − floor
     slotsUsed   = cohort.SlotsUsed()          // on-leave OR approved WFH
     excess      = slotsUsed − capacity

c. While excess > 0 and approved-WFH rows remain on d:
     withdraw the row with the latest settled_at (LIFO — the most recent grant yields
     first), fire the WFH state-change notification with a reason naming the approved
     leave, decrement excess.
```

If there are no approved-WFH rows left to withdraw, the day stays short. Nothing else is
invented to cover it — the guidance showed the admin the shortfall before they approved.

Implementation notes:

- The logic lives on the WFH service, not in the web handler:
  `Service.WithdrawWFHConflictingWithLeave(ctx, leave, actorUserID, actorName)`.
  The service already owns the floor math, the cohort, and the withdrawal primitives.
- Withdrawal uses the existing `db.WithdrawWFHRequest(ctx, id, adminUserID)` (the same
  call the admin withdraw handler makes) plus the `WFHStateChanged` notification, so the
  quota, the audit trail (`withdrawn_by`, `withdrawn_at`) and the member's notification all
  behave exactly as they do for a manual admin withdrawal.
- `wfh_requests` is `UNIQUE(member_id, date)` and `HasWFHRequestOnDate` reports a row in
  **any** status, so a withdrawn row blocks the recurring materializer from re-creating it.
  The withdrawal and the leave do not fight each other on the next materialisation pass.
- The withdrawal is not reversible by the member: the unique constraint means no new row
  can be created for that (member, date). This matches the existing manual-withdraw
  behaviour.

### Other write paths



| Path | Behaviour |
|---|---|
| Web `/leave/report` | creates a **proposal** |
| API `POST /api/v1/leave` | creates a **proposal** (breaking change; response reports `proposal_id` + status) |
| Admin CLI `support-rota leave report` | creates **leave** directly (admin's own decision is the approval) |
| Sick leave `/leave/report-sick` | creates **leave** directly, as today — a notification, not a request |

**The API coerces `member_id` to the caller's own member id for non-admins** (AGENTS.md
rule 3, create-with-owner), matching the web form and the existing API pattern in
`internal/api/handlers_wfh.go` and `handlers_swaps.go`. Today the endpoint takes
`member_id` straight from the body with no authorisation, so any authenticated non-admin
can create leave for anyone — that hole closes with this change.

### Notifications

`internal/notify` already has the outbox + worker. Two new events:
`LeaveApproved{ProposerMemberID, ProposerName, ActorName, StartDate, EndDate}` and
`LeaveDenied{ProposerMemberID, ProposerName, ActorName, StartDate, EndDate, DenialReason}`.
The proposer's **member id** is carried because the notifier resolves a recipient by id.

Each event needs **two** template files in `internal/notify/templates/` (the renderer
registers a subject and a body per kind):
`leave_approved.subject.tmpl` + `leave_approved.body.tmpl`, and the same pair for
`leave_denied`. They are picked up by the existing `//go:embed templates/*.tmpl` glob and
overridable via `NOTIFY_LEAVE_APPROVED_TXT_PATH` / `NOTIFY_LEAVE_APPROVED_SUBJECT_TXT_PATH`
(and the `_DENIED_` equivalents), matching `envKeyFor`.

The event payload's fields are added to the shared `notify.data` union struct and its
`toData` switch, and the kind is added to the renderer's kind list. Only the proposer is
notified. This is the first thing to cut if the scope needs shrinking.

### Configuration

| Var | Default | Meaning |
|---|---|---|
| `LEAVE_PLANNING_MONTHS` | `12` | How far ahead leave may be proposed, in months |

The on-site floor reuses `WFH_MIN_ONSITE_PERCENTAGE` and `WFH_MIN_ONSITE_ABSOLUTE`.

No feature flag: the feature ships when it works, and the API behaviour change is called
out in the release notes. (Say the word if you want a flag for a soft launch.)

## Files

**New** — `migrations/000032_add_leave_proposals.{up,down}.sql`,
`internal/database/sqlc/queries/leave_proposals.sql`, `internal/database/leave_proposals.go`,
`internal/web/leave_proposal_handlers.go`, `internal/web/leave_planning.go`,
`internal/web/templates/leave_planning.html`, `internal/web/templates/leave_queue.html`,
`internal/web/templates/leave_impact.html`, `internal/web/templates/partials/matrix.css`,
`internal/web/assets/js/leave-planning.js`,
`internal/notify/templates/leave_approved.subject.tmpl`,
`internal/notify/templates/leave_approved.body.tmpl`,
`internal/notify/templates/leave_denied.subject.tmpl`,
`internal/notify/templates/leave_denied.body.tmpl`,
`docs/LEAVE_PROPOSALS.md`, plus tests for each.

**Modified** — `internal/database/sqlc/schema.sql`, `internal/database/models.go`,
`internal/database/leave.go`, `internal/database/sqlc/queries/wfh_requests.sql` (a query
for the approved-WFH rows on a date, ordered by `settled_at`),
`internal/web/routes.go`, `internal/web/leave_handlers.go`,
`internal/web/templates/leave_report.html`, `internal/web/templates/leave_management.html`,
`internal/web/templates/dashboard.html` (matrix CSS moved to the shared partial),
`internal/web/templates/help.html`, `internal/api/handlers_leave.go` (create-with-owner
coercion + proposal creation), `internal/api/security_http_integration_test.go` (the
`report-leave` spec), `internal/web/leave_handlers_test.go` (three safety-net tests post a
hardcoded past `start_date`; they must use a future date), `internal/e2e/leave_test.go`
(a reported leave is now a proposal), `internal/notify/notify.go`, `internal/notify/events.go`,
`internal/notify/renderer.go`, `internal/wfh/service.go` (the auto-withdraw method),
`README.md`, `CONSOLIDATED_REFERENCE.md`.

`internal/rota/maintenance.go` is **not** modified: the far-future cover path is already
handled by the schedule generator.

## Testing

- **DB** — proposal CRUD, state transitions (illegal transitions rejected), overlap
  detection, materialisation on approval, transaction rollback, down migration.
- **Web** — board builder (counts, holidays, weekends, proposals vs. approved, aggregate
  verdict), queue rendering, proposal validation, impact fragment.
- **Engine** — approving leave outside the window creates no cover rows and does not move
  the cover rotation state; a date that later enters the window gets its cover from the
  normal schedule generation (regression test for the far-future path).
- **Security** — form-body + raw-HTTP safety-net tests for propose / approve / deny /
  cancel, per the AGENTS.md contract, including the API's member-id coercion.
- **WFH auto-withdraw** — approving a leave withdraws the leavee's own WFH row for that
  day; a day pushed over capacity withdraws other members' WFH rows LIFO until the floor
  holds; a day with no withdrawable WFH is left short; past dates are never touched.
- **API** — `POST /api/v1/leave` creates a proposal, does not create leave, and coerces a
  tampered `member_id` to the caller.

## Documentation (same commit as the code)

- `README.md` — feature bullet + `LEAVE_PLANNING_MONTHS` in the env-var table.
- `internal/web/templates/help.html` — "Leave proposals" section + the floor/guidance key.
- `CONSOLIDATED_REFERENCE.md` — new endpoints; the API behaviour change.
- `docs/LEAVE_PROPOSALS.md` — feature reference: schema, lifecycle, guidance formula,
  cover behaviour, ops queries ("what is still undecided?"), config.

## Risks

1. **Approved leave + already-approved WFH** is resolved by the auto-withdraw above, so the
   floor is kept rather than merely reported. The residual cost: the member whose WFH day
   was withdrawn has to re-plan that day, and cannot re-request it (the unique constraint on
   `(member_id, date)` blocks a new row, matching the existing manual-withdraw behaviour).
   The withdrawal is visible in the WFH admin page and notified to the member.
2. **The API behaviour change** breaks clients that call `POST /api/v1/leave` expecting
   leave, and closes an existing authorisation hole on the same endpoint. Both are called
   out in the release notes and `CONSOLIDATED_REFERENCE.md`.
3. **Two sources on the board** (proposals + leave) can disagree if a proposal is approved
   and the leave row is later edited directly. The board shows the leave row as truth and
   the proposal only while it is `proposed`.
4. **No deadline** means a proposal can sit undecided until its start date. The queue
   surfaces "starts in N days" and the board flags undecided proposals inside the window.
5. **Backdated admin proposals** materialise leave for past dates, which the daily purge
   then deletes — the audit trail stays on the proposal row.

---

## Appendix — decisions taken during implementation

The plan is the argument; these are the calls that were settled while building it, with what
each one costs if it turns out to be the wrong call.

1. **The API's response changed**: `{leave_id, covers}` became `{proposal_id, status,
   start_date, end_date}`. A request has no covers yet, so the covers array would always be
   empty. *Cost if wrong: every API client reading `leave_id` breaks.* Called out in the
   release notes and `CONSOLIDATED_REFERENCE.md`.
2. **The API coerces `member_id` to the caller for non-admins.** The endpoint took the id
   from the body with no authorisation check, so any authenticated non-admin could file
   leave for anyone. The web form already coerced it. *Cost if wrong: an integration that
   legitimately filed leave for another member now files it for itself.*
3. **The planning horizon applies to everyone, admins included.** The web form applied it to
   admins; the API did not. A request the board cannot render is invisible to the team.
   *Cost if wrong: an admin cannot record a request far in the future.*
4. **The on-site floor is the physical one.** The withdrawal works on the count the guidance
   shows — people actually in the office. The WFH *settlement* keeps its older, more
   permissive model (a permanently-remote member still counts as available capacity), so
   with such a member the two disagree and the leave approval is the stricter.
   *Cost if wrong: the settlement is more permissive than the leave approval — which was
   already true between the settlement and the dashboard.*
5. **A leave's own seat-cap-assigned or swapped WFH row is not withdrawn.** Those rows move
   through the reassign flow, which keeps the seat cap intact; withdrawing them here would
   free a seat without a replacement. The leavee's own voluntary WFH is withdrawn, which
   frees their quota slot too. *Cost if wrong: an involuntary WFH row survives a leave day.*
6. **The leave must already be committed before the auto-withdraw runs.** The headcount is
   read from the database, so the absence is only visible once the row exists. The service
   documents the precondition and the fixture matches production.
7. **A refused request returns 400 with the form re-rendered**, not the old 200. 401/403/409
   are reserved for the auth and conflict cases the AGENTS.md contract names.
8. **The request form redirects to the dashboard**, where the confirmation banner is
   rendered, not to `/leave/manage`. The requests list is one click away.
9. **The board's model is row-centric** (a lane per member, a cell per day) because that is
   what the table renders; a day-centric model cannot be transposed in a template.
10. **The matrix CSS was extracted verbatim** into `internal/web/assets/css/matrix.css` and
    is linked by `base.html`. The dashboard's mobile rules (hide the table, show the cards)
    stayed in `dashboard.html` on purpose: they would hide the planning board on a phone.
11. **The proposal's note, the type and the dates are validated on the server**, and an
    unknown member is a 400 rather than a 500.
12. **The proposal and the leave row are written in one transaction, with the conditional
    proposal update as the atomic gate** — a second admin approving the same request gets a
    409 without ever attempting the insert. The cover assignments happen after the commit,
    and a failure there is logged rather than turning a decided approval into an error.

**The note was dropped later (v0.43.0).** The requester's free text was read by nobody but
the admin deciding the request, and the team coordinates better with the dates and the
status. The column is gone (migration 000033); the notes that had been written went with it.

**A note on Go's reference layout**: `2006-01-02` is year-month-day; `2006-01-01` is
year-month-*month*, because `01` is the month and `02` is the day. The repository has no
other use of the latter.
