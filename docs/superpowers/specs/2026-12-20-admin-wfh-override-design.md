# An admin can set and clear a member's WFH for a date

**Date:** 2026-12-20
**Status:** draft — waiting for review
**Issue:** (created alongside this document)

## Intent

An earlier version of MadHatter removed WFH from a remote-working employee and left a
row behind that nothing can undo. The operator wants a way to put it right — and to put
other algorithm mistakes right — without opening the database.

## The gap, as it stands today

`wfh_requests` holds one row per (member, date) — `UNIQUE(member_id, date)` — and two
status-blind behaviours make a mistake permanent:

- The recurring materializer (`materializeForMember`, internal/wfh/recurring_materializer.go)
  skips a date when **any** row exists for (member, date) in **any** status
  (`HasWFHRequestOnDate`, internal/database/wfh_crud.go:477). That is deliberate — it is
  what preserves a member's own withdrawal — but it means a withdrawn or denied row left
  behind by an older version permanently blocks the materializer from recreating that
  contractual day. Re-toggling the member's recurring weekday on the team page does
  nothing for that date.
- The admin "Mark as WFH" action (`Service.MarkWFH`, internal/wfh/service.go:1102) is
  **today-only** by contract (`markWFHValidateDate`) and *inserts* a new row. With a dead
  row already on that date the insert hits the UNIQUE constraint, and the page answers
  "already marked" — which is wrong: the row is withdrawn, not marked.

There is no restore action. `ResurrectWFHRequest` exists in SQL but is reachable only
from the member's own re-submission path, resets the row to *pending* rather than
approved, and clears the recurring flag.

So today the only fix is SQL against the database file, with no audit trail.

## Goals

- An admin can set WFH for a member on a date — today, a future date, or a past date
  that needs correcting — whatever state the row is in.
- An admin can clear WFH for a member on a date.
- Both actions record who did it, and tell the member.
- The rota, the dashboard, the quota and the calendar all see the result, because the
  row is an ordinary approved row.

## Non-goals

- **A manual HAT (duty) override.** The operator's original request mentioned setting
  HAT assignments by hand; after regenerating the schedule their three-consecutive-days
  case was gone, and the remaining problem is the WFH one. The rota keeps regeneration
  and member-to-member swaps. A manual duty override is a possible follow-up, in its
  own issue.
- Changing a member's *contractual* weekdays or permanent-WFH flag. That is the team
  page's job (`/team/{id}/recurring-wfh`, `/team/{id}/permanent-wfh`).
- Changing the quota rules. An admin-set day bypasses the rails at the moment it is
  set, exactly as the existing admin mark does, but it still counts in the quota and
  the on-site floor afterwards, so the dashboard math stays honest.

## Decisions

| Decision | Choice | Why |
|---|---|---|
| Where the action lives | The existing admin WFH page (`/admin/wfh`) | The page already lists the members' WFH days and owns the withdraw action. A new page would split the feature. |
| Shape of the action | Two actions keyed on (member, date): **set** and **clear** | The row is keyed on (member, date); keying the action the same way makes every state reachable from one form. |
| The today-only mark | Replaced by the general set | One write path instead of two. The set form defaults to today, so the quick action survives as the default. |
| The "unmark" route | Replaced by clear | "Unmark an admin-marked row" is "clear (member, date)". Keeping both would leave two routes doing one job. |
| The per-row withdraw | Kept | It withdraws any row by id, including a pending request — a different capability. |
| A past date | Allowed | The motivating case is a correction to the past. |
| A weekend or holiday | Refused | WFH on a day nobody works is meaningless, and the existing mark already refuses holidays. |
| Quota and on-site floor | Bypassed at set time, counted afterwards | The same contract as the existing admin mark: the admin takes responsibility for the action, but the dashboard keeps counting the day. |
| A recurring row | Its `is_recurring` flag is preserved | The member's contract still holds that weekday. The admin's set puts the day back without rewriting the contract. |

## Design

### The service

`internal/wfh/service.go` — two methods beside the existing `MarkWFH`:

```go
// SetWFHForDate records that memberID worked from home on date. The
// row may not exist yet, or it may exist in any state: a withdrawn
// or denied row is resurrected to approved, keeping its recurring
// flag and recording the admin who set it.
func (s *Service) SetWFHForDate(ctx context.Context, memberID, date, actorUserID, actorName string) (database.WFHRequest, error)

// ClearWFHForDate withdraws the member's WFH on date. The row's
// audit trail keeps who withdrew it and when.
func (s *Service) ClearWFHForDate(ctx context.Context, memberID, date, actorUserID, actorName string) (database.WFHRequest, error)
```

`SetWFHForDate`:

1. The feature must be enabled (`ErrWFHDisabled`).
2. The date is parsed as `YYYY-MM-DD`; a malformed date is `ErrWFHInvalidDate`, a
   weekend and a holiday are refused (a new `ErrWFHOnWeekend` alongside the existing
   `ErrWFHOnHoliday`).
3. The member must exist (`ErrWFHMemberNotFound`).
4. The row for (member, date) is read:
   - **no row** → insert an approved, admin-marked row (`MarkAdminWFH` already does
     exactly this: `status='approved', is_admin_marked=1, marked_by, marked_at`).
   - **approved** → `ErrWFHDuplicateRequest`: the day is already set, and the UI says
     "already set" — which is now true.
   - **pending, denied, cancelled or withdrawn** → resurrect it to approved in one
     statement: `status='approved'`, `settled_at=now`, `withdrawn_by=NULL`,
     `withdrawn_at=NULL`, `is_admin_marked=1`, `marked_by=actor`, `marked_at=now`.
     `is_recurring` is left alone.
5. A duplicate insert (two admins, one date) is not an error: the service re-reads the
   row and takes the resurrect path.
6. The member is notified through `notify.WFHEvent`, with the actor's name in
   `ActorName`, exactly as the existing mark does.

`ClearWFHForDate`:

1. The row for (member, date) is read; no row is `ErrWFHNotFound`.
2. The row is withdrawn (`status='withdrawn'`, `withdrawn_by=actor`,
   `withdrawn_at=now`), which frees the quota slot.
3. The member is notified.

Note: clearing a *recurring* row withdraws that one day. It does not change the
member's contractual weekdays — the materializer leaves the withdrawn row alone (a row
exists in any status), so the day stays cleared until the admin sets it again or the
contract is changed on the team page.

### The database

`internal/database/wfh_crud.go` and `internal/database/sqlc/queries/wfh_requests.sql`:

- A new query, placed at the **end** of the query file (inserting it earlier breaks
  sqlc's re-parse of the `sqlc.arg` queries below it):

  ```sql
  -- name: SetAdminWFHForDate :execresult
  UPDATE wfh_requests
  SET status = 'approved',
      settled_at = ?,
      withdrawn_by = NULL,
      withdrawn_at = NULL,
      is_admin_marked = 1,
      marked_by = ?,
      marked_at = ?
  WHERE id = ?;
  ```

- A `SetAdminWFHForDate` wrapper on `*database.DB` that takes the row id and the actor
  and returns the error.
- `MarkAdminWFH` (the insert) is reused as it is.

### The web layer

`internal/web/wfh_handlers.go` and `internal/web/routes.go`:

- `POST /admin/wfh/set` — `handleAdminWFHSet`. The form carries `member_id` and
  `date` (the date field defaults to today). It calls `SetWFHForDate` and sets the
  existing `FlashKindMarkAdminWFH` flash with the outcome (`ok`, `already`,
  `error` + reason).
- `POST /admin/wfh/clear` — `handleAdminWFHClear`. The form carries `member_id` and
  `date`. It calls `ClearWFHForDate`.
- `POST /admin/wfh/mark` and `POST /admin/wfh/{id}/unmark` are removed, along with
  `handleAdminMarkWFH`, `handleAdminMarkWFHUnmark` and the `MarkWFH` service method
  they called. `GET /admin/wfh/mark` (the mark form page) is replaced by the set form
  on the admin page itself.
- `internal/web/templates/wfh_manage.html` — the page gains a "Set WFH" form (member
  dropdown + date input) next to the existing per-row actions, and each listed row
  gains a "Clear" button that posts (member, date) to the clear route.

Both routes live in the existing `safeRequireAdmin` group, and carry the same CSRF
protection as the other admin POSTs.

### What the operator sees

On `/admin/wfh`:

```
Set WFH
  Member      [ Ada          v ]
  Date        [ 2026-12-24  ]
  [ Set WFH ]

2026-12-24   Ada Sørensen   WFH (admin)        [ Clear ]
```

A cleared day disappears from the list on the next render, and the member's quota slot
is freed.

## Tests

Service (`internal/wfh/service_test.go`):

- set with no row → an approved, admin-marked row exists;
- set over a withdrawn row → approved, `withdrawn_by`/`withdrawn_at` cleared,
  `is_admin_marked` set, the actor recorded;
- set over a denied row and over a pending row → approved;
- set over a recurring withdrawn row → approved **and** `is_recurring` still 1;
- set over an approved row → `ErrWFHDuplicateRequest`;
- set on a weekend → refused; set on a holiday → refused; set for an unknown member →
  refused;
- clear → withdrawn with the actor recorded; clear with no row → `ErrWFHNotFound`;
- both actions notify the member, with the actor's name.

Handler (`internal/web/wfh_handlers_test.go`):

- the form body path: an admin sets WFH for a future date, and the row is approved;
- the raw-HTTP safety net (the pattern in `internal/web/leave_handlers_test.go`): a
  request without a session is refused with 401 and no row is written; a non-admin's
  request is refused and no row is written; a crafted `member_id` for a member that
  does not exist is refused and no row is written;
- a clear through the form withdraws the row and frees the quota slot.

Integration:

- after an admin sets WFH for a date, the dashboard/matrix and the quota count show
  the member as WFH on that date;
- after an admin clears it, the member is on-site again and the quota slot is free.

## Documentation

- `README.md` — the features list gains the admin action.
- `internal/web/templates/help.html` — the admin section gains a paragraph: how to set
  and clear a WFH day, and what it does to the quota.

## Risks

- Resurrecting a withdrawn row changes what the member sees in their own history: the
  row's `withdrawn_at` is cleared, so the audit trail of the original withdrawal is
  gone. The `marked_by`/`marked_at` columns carry the new truth — who set it and when —
  but the original withdrawal's timestamp does not survive. Accepting that is the price
  of one row per (member, date); the alternative is a second table.
- The `UNIQUE(member_id, date)` constraint means a member can hold only one WFH row per
  date. An admin cannot record "half a day WFH" — out of scope.
