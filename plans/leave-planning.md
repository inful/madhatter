# Leave Planning — Implementation Plan

## Goal

Add a year-ahead leave planning workflow on top of the existing
`leave_records` table so members can submit preferred leave up to a year
in advance, admins can approve / deny around configurable deadline windows
(summer, christmas, easter, …), and a month-at-a-time matrix gives the
team an at-a-glance "who is on-site, and how many" answer.

The existing rota engine keeps producing cover assignments as it does
today; the only engine change is that cover creation is **deferred** for
leave whose start date is outside the 14-day maintenance window, so a
year-out request doesn't lock in a cover slot before it needs to.

## Non-Goals (v1)

- Drag-and-drop multi-day editing in the matrix (the existing modal
  handles edits fine).
- Auto-rebalance suggestions ("if A moves, coverage is fine").
- Quota tracking per member (not asked for; the WFH feature already
  covers that).
- Year-at-a-glance view (12 mini-months side-by-side). The matrix is
  month-at-a-time only.
- Multi-day leave bars in the matrix (per-day cells only).
- Pairing a single leave request with multiple windows (FK is
  single-valued).
- Soft-deleting past leave. Today's hard-delete sweep keeps running.

## Locked Decisions

| #  | Decision |
|----|----------|
|  1 | New lifecycle: `preferred → approved → assigned` (engine) and `preferred → denied` / `preferred\|approved → cancelled`. Existing `pending` and `assigned` rows are backfilled into `preferred` and `approved` respectively by migration 30. |
|  2 | Status default for new self-reports is **`preferred`** (admin must approve). Without this, the "deadline" concept has nothing to gate. |
|  3 | Conferences follow the same preferred/approved lifecycle as leave. No special-case auto-approval. |
|  4 | Window auto-close: a daily ticker flips a window to `closed` when `deadline_at < now()`. Still-pending preferred requests stay preferred — admin reviews them in `/admin/leave/queue`. No auto-approval on silence. |
|  5 | Cover deferral: `ScheduleMaintenance.HandleLeaveChange` is a no-op when `leave.start_date > today + maintenanceWindow`. `EnsureSchedule` picks the deferred row up on the next daily pass when the date enters the window. |
|  6 | Window storage: new admin-editable `leave_windows` table (id, name, start_date, end_date, deadline_at, status, notes, timestamps). |
|  7 | Visualization axis: per-day, month-at-a-time, lane-style (one lane per active team member + an on-site heatmap header). Each day-cell shows a status chip; the heatmap cell background is coloured green/yellow/red/dark-red by on-site count vs. `TotalActive`. |
|  8 | Heatmap thresholds: `≥80%` green / `50-80%` yellow / `<50%` red / `≤floor` dark red. Tunable via env var (`LEAVE_ONSITE_HEATMAP_THRESHOLDS`) without redeploy. |
|  9 | Permanent-WFH members count as off-site on their contractual days in the on-site headcount (matches the dashboard's `wfhFloor` semantics). |
| 10 | On-site count formula: `TotalActive - WFHCount - LeaveCount(preferred+approved) - ConferenceCount`. |
| 11 | New routes (admin): `GET/POST /admin/leave/windows`, `POST /admin/leave/windows/{id}/edit`, `POST .../close`, `POST .../reopen`. |
| 12 | New routes (admin): `GET /admin/leave/queue?window={id}` (bulk approve/deny), `POST /leave/{id}/approve`, `POST /leave/{id}/deny`. |
| 13 | New route (owner or admin): `POST /leave/{id}/cancel`. Mirrors `HandleLeaveDelete` for cover cleanup. |
| 14 | New route (all): `GET /leave/planning?month=YYYY-MM`. Defaults to the current month. |
| 15 | Feature flag: `LEAVE_PLANNING_ENABLED` (default `false` until phase 5 lands, then `true`). Gates `/leave/planning`, the queue, and the admin window pages. Backend lifecycle + cover deferral are always active once migration 30 lands — the flag is purely a UX gate. |
| 16 | Security: every new mutation handler enforces the AGENTS.md contract — 401 on missing session, authorize-before-parse, silent coercion for create-with-owner / 403 for modify-existing. Raw-HTTP safety-net tests are added for each new mutation handler. |
| 17 | Notifications: use the existing `internal/notify.Notifier` (outbox + worker drain). New text templates `leave_approved.txt` and `leave_denied.txt` bundled via `//go:embed`, overridable via `NOTIFY_LEAVE_APPROVED_TXT_PATH` / `NOTIFY_LEAVE_DENIED_TXT_PATH` env vars (mirrors the calendar template override pattern). |
| 18 | Calendar / ICS: `preferred` leave renders as `STATUS:TENTATIVE`, `approved` as `STATUS:CONFIRMED`, `denied` / `cancelled` as omitted. Matches RFC 5545 intent. Easy to flip in phase 7. |
| 19 | Delete sweep: keep `DeleteExpiredLeaveRecords` running as today. The planning view filters to `start_date >= today`, so past leave being absent is invisible to users. Switching to soft-delete is a separate follow-up if audit needs it. |
| 20 | Migration slot 30 (000001–000029 are taken). `internal/database/sqlc/schema.sql` is updated to match. `sqlc generate` is run in the same commit. |

---

## 1. Schema (one migration)

> **Migration numbering note.** Existing migrations occupy slots 000001–000029. The new migration lands at slot 30. The down migration uses the table-rename-and-rebuild recipe (codebase convention; see `000002_remove_leave_type.down.sql` for the SQLite pattern), since SQLite can't `ALTER TABLE … DROP CONSTRAINT`.

### `000030_add_leave_planning.up.sql`

```sql
-- New admin-editable window table.
CREATE TABLE IF NOT EXISTS leave_windows (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    start_date  DATE NOT NULL,
    end_date    DATE NOT NULL,
    deadline_at DATETIME NOT NULL,
    status      TEXT NOT NULL DEFAULT 'open'
                CHECK (status IN ('open', 'closed')),
    notes       TEXT,
    created_at  DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at  DATETIME DEFAULT CURRENT_TIMESTAMP,
    CHECK (end_date >= start_date)
);
CREATE INDEX IF NOT EXISTS idx_leave_windows_deadline
    ON leave_windows(deadline_at, status);

-- Extend leave_records.
ALTER TABLE leave_records ADD COLUMN leave_window_id TEXT
    REFERENCES leave_windows(id) ON DELETE SET NULL;
ALTER TABLE leave_records ADD COLUMN decided_by TEXT
    REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE leave_records ADD COLUMN decided_at DATETIME;
ALTER TABLE leave_records ADD COLUMN denial_reason TEXT;
CREATE INDEX IF NOT EXISTS idx_leave_records_window
    ON leave_records(leave_window_id);
CREATE INDEX IF NOT EXISTS idx_leave_records_status_date
    ON leave_records(status, start_date);

-- Pin the new status set via SQLite's table-rename-and-rebuild.
CREATE TABLE leave_records_new (
    id              TEXT PRIMARY KEY,
    member_id       TEXT NOT NULL,
    start_date      DATE NOT NULL,
    end_date        DATE NOT NULL,
    cover_member_id TEXT,
    status          TEXT NOT NULL
                    CHECK (status IN ('preferred','approved','denied','cancelled','assigned')),
    leave_type      TEXT NOT NULL DEFAULT 'leave' CHECK (leave_type IN ('leave', 'conference')),
    leave_window_id TEXT REFERENCES leave_windows(id) ON DELETE SET NULL,
    decided_by      TEXT REFERENCES users(id) ON DELETE SET NULL,
    decided_at      DATETIME,
    denial_reason   TEXT,
    created_at      DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (member_id) REFERENCES team_members(id) ON DELETE CASCADE,
    FOREIGN KEY (cover_member_id) REFERENCES team_members(id) ON DELETE SET NULL
);
INSERT INTO leave_records_new
    (id, member_id, start_date, end_date, cover_member_id, status,
     leave_type, leave_window_id, decided_by, decided_at, denial_reason,
     created_at)
SELECT
    id, member_id, start_date, end_date, cover_member_id,
    CASE status
        WHEN 'assigned' THEN 'approved'
        WHEN 'pending'  THEN 'preferred'
        ELSE status
    END,
    leave_type, leave_window_id, decided_by, decided_at, denial_reason,
    created_at
FROM leave_records;
DROP TABLE leave_records;
ALTER TABLE leave_records_new RENAME TO leave_records;

-- Recreate the indexes we dropped with the table.
CREATE INDEX IF NOT EXISTS idx_leave_records_date
    ON leave_records(start_date, end_date);
```

### `000030_add_leave_planning.down.sql`

```sql
-- Reverse the lifecycle back to the old status set, drop the new
-- columns, then drop leave_windows. Keep the migration reversible end-
-- to-end so a re-deploy doesn't strand test environments.
UPDATE leave_records SET status = 'pending'  WHERE status = 'preferred';
UPDATE leave_records SET status = 'assigned' WHERE status = 'approved';
-- Anything still 'denied' or 'cancelled' loses information; we coerce
-- to 'pending' so the CHECK accepts it.
UPDATE leave_records SET status = 'pending'
    WHERE status IN ('denied', 'cancelled', 'assigned');

CREATE TABLE leave_records_old (
    id              TEXT PRIMARY KEY,
    member_id       TEXT NOT NULL,
    start_date      DATE NOT NULL,
    end_date        DATE NOT NULL,
    cover_member_id TEXT,
    status          TEXT NOT NULL,
    leave_type      TEXT NOT NULL DEFAULT 'leave' CHECK (leave_type IN ('leave', 'conference')),
    created_at      DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (member_id) REFERENCES team_members(id) ON DELETE CASCADE,
    FOREIGN KEY (cover_member_id) REFERENCES team_members(id) ON DELETE SET NULL
);
INSERT INTO leave_records_old
    (id, member_id, start_date, end_date, cover_member_id, status, leave_type, created_at)
SELECT id, member_id, start_date, end_date, cover_member_id, status, leave_type, created_at
FROM leave_records;
DROP TABLE leave_records;
ALTER TABLE leave_records_old RENAME TO leave_records;
CREATE INDEX IF NOT EXISTS idx_leave_records_date
    ON leave_records(start_date, end_date);

DROP TABLE IF EXISTS leave_windows;
```

### Schema sync

- `internal/database/sqlc/schema.sql` is updated to match the new shape (mirror the migration in plain `CREATE TABLE` form so sqlc generates the right types).
- `sqlc generate` is run in the same commit.

### Go constants (`internal/database/models.go`)

```go
const (
    LeaveStatusPreferred = "preferred"
    LeaveStatusApproved  = "approved"
    LeaveStatusDenied    = "denied"
    LeaveStatusCancelled = "cancelled"
    LeaveStatusAssigned  = "assigned" // internal: cover rows exist
)

// IsValidLeaveStatus mirrors IsValidLeaveType; lets handlers reject
// bad values at the boundary with a clearer message than the DB
// CHECK constraint.
func IsValidLeaveStatus(v string) bool { /* … */ }
```

The existing `LeaveTypeLeave` / `LeaveTypeConference` constants stay as-is.

### State machine (enforced in handlers, not DB triggers)

```
preferred  ──admin──>  approved  ──engine──> assigned
    │                     │
    │                     └──admin deny──> denied
    └──user cancel──>  cancelled        (any state → cancelled if owner or admin)
```

Re-approving a denied row, or denying an approved row, is a 409 — no silent flips.

---

## 2. Phase plan

Each phase is independently shippable. The feature flag (`LEAVE_PLANNING_ENABLED`, default `false` until phase 5 lands, then `true`) gates the new pages so backend churn doesn't break the existing `/leave/manage` flow for users.

### Phase 1 — Schema & lifecycle (no UI change)

- Migration 30 + sqlc regen + `models.go` constants.
- `internal/database/leave.go` wrapper updates (existing `CreateLeaveRecord`, `UpdateLeaveRecord`, `GetLeaveByID`, `GetLeaveRecords` keep their signatures; new constants replace the bare strings).
- Status transition helper: `internal/database/leave_status.go` with `TransitionLeaveStatus(ctx, leaveID, fromStatus, toStatus, actorUserID, denialReason)` using a single `UPDATE … WHERE id = ? AND status = ?` so the lifecycle is atomic.
- Unit tests in `internal/database/leave_test.go`:
  - `CreateLeaveRecord` defaults status to `preferred`.
  - Status transitions honour the state machine; illegal transitions return a sentinel `ErrInvalidStatusTransition`.
  - Window CRUD (insert, list, close, reopen).
  - Backfill semantics on the migration path (covered by a fresh-DB test that applies migration 30 on a DB seeded with old-status rows).

### Phase 2 — Cover deferral (engine-internal)

- `internal/rota/maintenance.go`:
  - `HandleLeaveChange` early-returns when `leave.StartDate.After(windowEnd)` where `windowEnd = today + sm.maintenanceWindow` (the existing 14-day constant — exposed as a struct field so tests can shrink it).
  - `EnsureSchedule` gains a small loop near the end that scans for `approved` leave whose `start_date <= windowEnd + 1 day` and that don't have cover rows yet, and calls `engine.AssignCoversForLeave` on each.
- Tests in `internal/rota/maintenance_test.go`:
  - Filing leave for next year doesn't create cover rows.
  - Filing leave for tomorrow creates cover rows as today.
  - Editing leave that's now inside the window runs `HandleLeaveChange` and creates the cover rows.
  - The deferred sweep picks up rows that cross the window boundary between two maintenance passes.
- Use `synctest` (Go 1.25+) for the deferred-sweep tests so the timing isn't flaky. See `.claude/skills/testing-synctest/SKILL.md`.

### Phase 3 — Window admin UI

- New handlers in `internal/web/admin_leave_windows.go`:
  - `handleAdminLeaveWindows` (GET).
  - `handleAdminLeaveWindowCreate` (POST).
  - `handleAdminLeaveWindowEdit` (POST).
  - `handleAdminLeaveWindowClose` (POST).
  - `handleAdminLeaveWindowReopen` (POST).
- New template `internal/web/templates/admin_leave_windows.html`.
- New JS shim `internal/web/assets/js/admin-leave-windows.js` (mirrors `leave-management.js`).
- Window auto-close: small addition to the existing daily ticker in `internal/api/server.go`.
- Enforcement on `/leave/report`: when the form's `start_date` falls inside a `closed` window or past `deadline_at`, surface a 400 with a clear message.
- Tests:
  - Window CRUD integration test (`internal/web/admin_leave_windows_test.go`).
  - Refuse-to-submit-when-closed test on `/leave/report`.
  - Auto-close tick test using `synctest`.

### Phase 4 — Admin approve / deny / cancel handlers + status filter

- New handlers in `internal/web/leave_handlers.go` (or a new file `internal/web/leave_admin_handlers.go`):
  - `handleLeaveApprove` (POST, admin only).
  - `handleLeaveDeny` (POST, admin only; optional `denial_reason` form field).
  - `handleLeaveCancel` (POST, owner or admin).
- All three: 401 on missing session; load the row before parsing the form body; check `canMutateLeave`; transition status atomically; on approve, call `HandleLeaveChange` (which now defers); on deny, emit a notification.
- `/leave/manage` template updates:
  - Status filter chips (All / Preferred / Approved / Denied / Cancelled) at the top of the table.
  - `decided_by`, `decided_at`, `denial_reason` rendered as new columns when status = denied.
  - "Plan with this team" button linking to `/leave/planning`.
- Tests:
  - Each new handler gets a form-body test AND a raw-HTTP safety-net test (per AGENTS.md "Security Guarantees").
  - 401 on missing session.
  - 403 on non-admin trying to approve.
  - 403 on non-owner trying to cancel.

### Phase 5 — `/leave/planning` page (the centerpiece)

This is the phase that flips `LEAVE_PLANNING_ENABLED` to default-on.

- New handler `handleLeavePlanning` (GET, all authenticated users; admins see all members, members see the same data — the "self vs other" filtering is implicit because everyone needs the same planning view to make decisions).
- New data builder `internal/web/planning_data.go`:
  - `buildPlanningMatrix(ctx, db, memberIDByEmail, month time.Time) (*planningMatrix, error)`.
  - Loads active team members, leave overlapping the month, approved WFH overlapping the month, holidays overlapping the month.
  - Computes per-day `OnsiteCount` using the formula in locked decision #10.
- New template `internal/web/templates/leave_planning.html`:
  - Header: month nav (prev / today / next), window badges with days-until-deadline, approval queue link.
  - Heatmap header lane: one cell per day, background-coloured by count.
  - Member lanes: one per active member, sorted by name; each cell is a status chip with the same palette as the dashboard matrix.
  - Holiday / weekend columns rendered as gray and labelled with the holiday name.
  - Sticky left column for member names.
  - Cell popover: leave details + actions (edit / cancel / approve / deny) gated by the security contract.
  - Empty-cell click: opens the existing `/leave/report` modal with `member_id` and `start_date` pre-filled.
- New JS shim `internal/web/assets/js/leave-planning.js`:
  - Popover wiring (delegate from `[data-cell]` clicks).
  - Heatmap colour computation inlined as a CSS-class lookup (we don't compute `hsl()` in JS — the template bakes the class).
- Approval queue page (`/admin/leave/queue?window={id}`):
  - Lists preferred requests in the window.
  - Bulk select + bulk approve / deny.
  - Optional denial reason field.
- Tests:
  - `buildPlanningMatrix` unit tests (counts, overlap, weekend/holiday handling).
  - End-to-end integration test: member submits → admin approves → status flips → matrix reflects it.
  - Heatmap colour class assignment test (given TotalActive and counts, verify the right class is applied).

### Phase 6 — Notifications

- `internal/notify` already exposes the producer surface; we add events, not infrastructure.
- New event payloads:
  - `LeaveApproved{ActorName, MemberName, StartDate, EndDate, DeepLink}`.
  - `LeaveDenied{ActorName, MemberName, StartDate, EndDate, DenialReason, DeepLink}`.
  - `LeaveWindowClosing{AdminName, WindowName, PendingCount, QueueURL}` (admin-targeted).
- New text templates `internal/notify/templates/leave_approved.txt` and `leave_denied.txt`, bundled via `//go:embed` and overridable via `NOTIFY_LEAVE_APPROVED_TXT_PATH` / `NOTIFY_LEAVE_DENIED_TXT_PATH` (mirrors the calendar template override pattern).
- Wire the events into `handleLeaveApprove`, `handleLeaveDeny`, and the auto-close tick.
- Tests: render the templates with a fake payload; assert they include the actor name and the deep link.

### Phase 7 — Calendar / ICS `STATUS:TENTATIVE`

- `internal/calendar/ical.go`: when rendering a leave event, choose `STATUS:TENTATIVE` for `preferred`, `STATUS:CONFIRMED` for `approved` and `assigned`, omit the property for `denied` / `cancelled`.
- Update `TestICalGenerator_LeaveEventAllDay` (and add a new `TestICalGenerator_LeaveStatusPreferred`) to cover both states.

---

## 3. New files

- `internal/database/leave_status.go` — lifecycle helper.
- `internal/database/leave_windows.go` — window CRUD wrapper around sqlc.
- `internal/database/sqlc/queries/leave_windows.sql` — sqlc queries for windows.
- `internal/database/sqlc/queries/leave_records.sql` — extended with new status-filter / window-filter queries (e.g., `GetLeaveByWindow`, `GetLeaveByStatus`).
- `internal/web/admin_leave_windows.go` — admin handlers.
- `internal/web/admin_leave_windows_test.go`.
- `internal/web/leave_admin_handlers.go` — approve / deny / cancel.
- `internal/web/leave_admin_handlers_test.go` (with raw-HTTP safety nets).
- `internal/web/planning_data.go` — matrix builder.
- `internal/web/leave_planning.go` — planning handler.
- `internal/web/leave_planning_test.go`.
- `internal/web/leave_queue.go` — admin queue handler.
- `internal/web/leave_queue_test.go`.
- `internal/web/templates/admin_leave_windows.html`.
- `internal/web/templates/leave_planning.html`.
- `internal/web/templates/leave_queue.html`.
- `internal/web/assets/js/admin-leave-windows.js`.
- `internal/web/assets/js/leave-planning.js`.
- `internal/notify/templates/leave_approved.txt` and `leave_denied.txt`.
- `migrations/000030_add_leave_planning.up.sql` and `.down.sql`.
- `docs/LEAVE_PLANNING.md` — user-facing feature reference (ships with phase 5).

## 4. Modified files

- `internal/database/leave.go` — replace bare status strings with the new constants; surface `IsValidLeaveStatus`.
- `internal/database/models.go` — add the new constants.
- `internal/database/sqlc/schema.sql` — mirror the migration.
- `internal/rota/maintenance.go` — deferral logic in `HandleLeaveChange`; deferred-cover sweep in `EnsureSchedule`.
- `internal/web/routes.go` — new routes + `LEAVE_PLANNING_ENABLED` flag check.
- `internal/web/leave_handlers.go` — window enforcement on the report form.
- `internal/web/leave_handlers_test.go` — refuse-to-submit-when-closed test.
- `internal/web/templates/leave_management.html` — status filter chips, decision metadata columns, "Plan with this team" button.
- `internal/web/templates/leave_report.html` — window dropdown.
- `internal/web/templates/leave_management.html` (and any partial used by the cell popovers).
- `internal/api/server.go` — auto-close ticker hook.
- `internal/calendar/ical.go` — `STATUS:TENTATIVE` mapping.
- `README.md` — feature bullet + new env vars.
- `internal/web/templates/help.html` — "Leave planning" section.
- `CONSOLIDATED_REFERENCE.md` — new endpoints.
- `internal/notify/notify.go` and `events.go` — new event payloads + renderers.

## 5. Documentation triggers (per AGENTS.md)

- `README.md` — add "Leave planning" bullet to Features; add `LEAVE_PLANNING_ENABLED` and `LEAVE_ONSITE_HEATMAP_THRESHOLDS` to the env-vars table.
- `internal/web/templates/help.html` — add a "Leave planning" section explaining preferred/approved/denied, the window concept, and the heatmap colour key.
- `CONSOLIDATED_REFERENCE.md` — add the new endpoints with method + path + auth.
- `docs/LEAVE_PLANNING.md` (new) — feature reference: schema, state machine, window lifecycle, deferral behaviour, notification hooks, ops queries ("how many pending for window X", "who's approved for window Y").
- All ship in the same commit as the code that introduces them.

## 6. Out-of-scope follow-ups (deferred)

- Soft-deleting past leave instead of hard-deleting (audit / history needs).
- Multi-window tagging (one leave row in multiple windows).
- Drag-and-drop editing in the matrix.
- Year-at-a-glance view (12 mini-months side-by-side).
- Pairwise co-presence for leave days (only present in WFH today).
- "Auto-rebalance" suggestions ("if A moves here, coverage is fine").

---

## 7. Implementation order

The dependency graph drives the order below. Each step is independently shippable behind the feature flag (which is `false` until phase 5).

1. **Phase 1** — schema + status constants + lifecycle.
2. **Phase 2** — cover deferral (engine-internal).
3. **Phase 3** — window admin UI.
4. **Phase 4** — admin approve / deny / cancel handlers + status filter on `/leave/manage`.
5. **Phase 5** — `/leave/planning` page. Flip `LEAVE_PLANNING_ENABLED` default to `true`.
6. **Phase 6** — notifications.
7. **Phase 7** — calendar `STATUS:TENTATIVE`.

Phase 5 is the dependency root for the doc updates in `docs/LEAVE_PLANNING.md` — the user-facing reference is gated on the matrix landing.

## 8. Risks worth flagging

1. **Heatmap thresholds** depend on team size. Defaults (`80/50/floor`) are reasonable for a team of ~10. Tunable via env var.
2. **Permanent-WFH counting** is consistent with the dashboard's `wfhFloor` but worth documenting in the help page.
3. **Cancelling an `assigned` leave** is out of scope for v1; `HandleLeaveDelete` already handles cover cleanup, so adding a v1.1 handler is purely a route + UI change.
4. **Cross-window leave** uses a single FK, not a join table. People planning Christmas + a summer day get two rows.
5. **`DeleteExpiredLeaveRecords` keeps running** (per your "keep today's behavior"). Switching to soft-delete is a separate follow-up if audit needs it.
