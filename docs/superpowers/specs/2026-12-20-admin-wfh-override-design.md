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
- An admin can clear WFH for a member on a date, whatever state the row is in.
- Both actions record who did it, and tell the member.
- The dashboard, the quota, the leave guidance and the calendar all see the result,
  because the row is an ordinary approved row.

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
| The id-based withdraw | Replaced on the admin page by clear; the route itself may go | `database.withdrawWFH` refuses anything that is not `approved`, refuses a date that has passed and refuses `origin='assigned'`/`'swap'`. It cannot do what clear has to do. **If removing the route orphans `database.WithdrawWFHRequest`, the builder removes the method in the same change** — the CI dead-code gate fails on new dead code. |
| A past date | Allowed | The motivating case is a correction to the past. |
| A weekend or holiday | Refused | `ErrWFHOnWeekend` and `ErrWFHOnHoliday` already exist and are already in the `WFHErrorFor` table — they are reused, not re-invented. |
| `origin` on a resurrected row | Set to `ad_hoc` | The quota counts voluntary days and excludes `origin='assigned'` (the picker's rows are the team's choice, not the member's). An admin-set day is the member's day, so it must count — and the calendar must stop labelling it "system-assigned … request a swap". `is_admin_marked=1` and `marked_by` keep the provenance. |
| May clear withdraw a picker-assigned row | Yes | The admin is overriding the picker. The seat cap is the team's balance, and the admin takes responsibility — the same contract as the existing admin mark, which bypasses the on-site floor. |
| Quota and on-site floor | Bypassed at set time, counted afterwards | Same contract as the existing admin mark: the admin takes responsibility for the action, but the dashboard keeps counting the day. |
| An admin-set day and the leave floor | The leave floor must not withdraw it | The leave-approval path withdraws voluntary rows (`origin='ad_hoc'`/`'recurring'`) newest-settled-first, so an admin-set row (settled now) would be exactly the one it frees first. A correction the system undoes on the next leave approval is not a correction. The floor's withdrawal query therefore skips `is_admin_marked = 1`. The cost is stated plainly: an admin-set day can push the team below the on-site floor. |
| A recurring row | Its `is_recurring` flag is preserved | The member's contract still holds that weekday. The admin's set puts the day back without rewriting the contract. |
| Which members | The service accepts any existing member, including a deactivated one | The motivating case is a row left behind for someone who has since left. The form's dropdown lists active members; a row on the admin page carries the member and the date, so a departed member's dead row is still reachable through clear. |
| What the admin list shows | A window of rows: the last 90 days and the next 90, in every state, minus the healthy recurring rows | The motivating case is a dead row (withdrawn or denied) left by an older version — and a dead **recurring** row is the most likely one, because the recurring materializer creates exactly those. Today the list hides them: `filterAdminActionable` drops past dates and recurring rows, so the row that took WFH away is invisible. The window is read from the database with `GetWFHRequestsByDateRange`, not from `GetAllWFHRequests`, so the page stays bounded. The healthy recurring rows stay hidden — they are the member's contract, the team page shows that, and there are many of them. |
| The request horizon | Not bound by `WFH_REQUEST_HORIZON_DAYS` | That horizon is the member's submission rule. An admin recording reality is not a submission. The rota horizon still applies to what the calendar shows. |
| The quota | Never consulted by the admin path | The quota is the member's own entitlement, and the member's own request path is where it is checked (`CheckQuota` is called by the web and API request handlers and by the member's "report today" button — nowhere else). The admin path does not call it, so an admin can set a day that takes the member past their quota. The day still counts afterwards, so the quota shows the truth and the member's own requests are subject to what is left. |
| A range of days | The set takes a range; the single date is a range of one | A travelling employee works from home for the length of a trip. Setting five days one form at a time is five submissions, and a weekend inside the trip is not a mistake — it is simply not a working day. |
| The weekends and the holidays inside a range | Skipped | The single-date path refuses a weekend, because a lone weekend date is a mistake. Inside a range it is not one. |
| The length of a range | At most 90 days | A typo in the "from" field must not create a year of rows. 90 days is the horizon the codebase already uses for a member's own requests. |
| The past-period purge | Stands | `Service.PurgePastPeriods` hard-deletes rows older than the previous quota period, so a correction to a date older than one period does not survive the next scheduler tick. The admin is fixing the recent past, not the archive. |

## Design

### The service

`internal/wfh/service.go` — two methods beside the existing `MarkWFH`:

```go
// SetWFHForDate records that memberID worked from home on date. The
// row may not exist yet, or it may exist in any state: a withdrawn
// or denied row is resurrected to approved, keeping its recurring
// flag and recording the admin who set it.
func (s *Service) SetWFHForDate(ctx context.Context, memberID, date, actorUserID, actorName string) (database.WFHRequest, error)

// SetWFHForRange records that memberID worked from home on every
// working day between from and to, and returns the dates it set.
// The weekends and the holidays in the range are skipped: a trip
// spans them, and a weekend inside a trip is not a mistake.
func (s *Service) SetWFHForRange(ctx context.Context, memberID, from, to, actorUserID, actorName string) ([]string, error)

// ClearWFHForDate withdraws the member's WFH on date. The row's
// audit trail keeps who withdrew it and when.
func (s *Service) ClearWFHForDate(ctx context.Context, memberID, date, actorUserID, actorName string) (database.WFHRequest, error)
```

**The quota is not consulted.** Neither setter calls `CheckQuota`. The quota is the
member's own entitlement, and it is checked where the member asks for something
(`CheckQuota` is called by the web and API request handlers and by the member's
"report today" button — nowhere else). An admin recording reality is not a member
asking, so the quota never blocks the admin. The day the admin sets still counts
afterwards, so the quota shows the truth and the member's own requests are subject to
what is left of it.

`SetWFHForDate`:

1. The feature must be enabled (`ErrWFHDisabled`).
2. The date is parsed as `YYYY-MM-DD`; a malformed date is `ErrWFHInvalidDate`, a
   weekend is `ErrWFHOnWeekend`, a holiday is `ErrWFHOnHoliday`.
3. The member must exist (`ErrWFHMemberNotFound`).
4. The row for (member, date) is read:
   - **no row** → insert an approved, admin-marked row (`MarkAdminWFH` already does
     exactly this: `status='approved', is_admin_marked=1, marked_by, marked_at`; the
     `origin` column's default is `ad_hoc`).
   - **approved** → `ErrWFHDuplicateRequest`: the day is already set, and the UI says
     "already set" — which is now true.
   - **pending, denied, cancelled or withdrawn** → resurrect it to approved in one
     statement: `status='approved'`, `settled_at=now`, `withdrawn_by=NULL`,
     `withdrawn_at=NULL`, `is_admin_marked=1`, `marked_by=actor`, `marked_at=now`,
     `origin='ad_hoc'`. **`is_recurring` is left alone**, so a recurring row stays a
     recurring row.
5. A duplicate insert (two admins, one date) is not an error: the service re-reads the
   row and takes the resurrect path.
6. The member is notified through `notify.WFHEvent`, with the actor's name in
   `ActorName`, exactly as the existing mark does.

`SetWFHForRange`:

1. The feature must be enabled, the member must exist, and the range must be
   well-formed: `from` and `to` are `YYYY-MM-DD`, `from` is not after `to`, and the
   range spans at most 90 days (`ErrWFHDateTooFar` — the same sentinel the member's
   own path uses for a date too far ahead).
2. The days are walked from `from` to `to`. The weekends and the holidays are
   **skipped**: they are not working days, and a trip spans them.
3. Each remaining day goes through `SetWFHForDate`, so the range and the single day
   share one code path — the insert, the resurrect, `origin='ad_hoc'`, the audit
   fields and the notification.
4. The dates that were set are returned, so the flash can say what happened.

`ClearWFHForDate`:

1. The row for (member, date) is read; no row is `ErrWFHNotFound`.
2. The row is withdrawn (`status='withdrawn'`, `withdrawn_by=actor`,
   `withdrawn_at=now`), which frees the quota slot. **This is not
   `database.withdrawWFH`**: that method refuses non-approved rows, refuses a date
   that has passed and refuses `origin='assigned'`/`'swap'`. An admin clearing a dead
   row — withdrawn, denied, pending, or a picker-assigned row — must be allowed to do
   exactly that, so clear writes its own statement.
3. The member is notified.

Note: clearing a *recurring* row withdraws that one day. It does not change the
member's contractual weekdays — the materializer leaves the withdrawn row alone (a row
exists in any status), so the day stays cleared until the admin sets it again or the
contract is changed on the team page.

### The database

`internal/database/wfh_crud.go` and `internal/database/sqlc/queries/wfh_requests.sql`:

- A new query, placed at the **end** of the query file (the repo's convention for new
  queries):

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

  The generated parameter struct is positional:
  `SetAdminWFHForDateParams{SettledAt, MarkedBy, MarkedAt, ID}`.

- A `SetAdminWFHForDate` wrapper on `*database.DB` that takes the row id and the actor
  and returns the error.
- A new query for the clear path, on the same pattern, setting
  `status='withdrawn', withdrawn_by=?, withdrawn_at=CURRENT_TIMESTAMP`.
- `MarkAdminWFH` (the insert) is reused as it is.
- The leave floor's withdrawal query (`pickWithdrawableWFH`) gains
  `AND is_admin_marked = 0`, so a leave approval cannot undo an admin's correction.

Run `sqlc generate` and commit the generated code with the query change.

### The web layer

`internal/web/wfh_handlers.go`, `internal/web/routes.go`,
`internal/web/templates/wfh_manage.html`:

- `POST /admin/wfh/set` — `handleAdminWFHSet`. The form carries `member_id`, `date_from`
  and an optional `date_to` (empty means a single day; `date_from` defaults to today).
  A single day calls `SetWFHForDate`; a range calls `SetWFHForRange`. Both set the
  existing `FlashKindMarkAdminWFH` flash with the outcome (`ok`, `already`, `error` +
  reason) — for a range, the ok-flash says how many days were set and which days were
  skipped.
- `POST /admin/wfh/clear` — `handleAdminWFHClear`. The form carries `member_id` and
  `date`. It calls `ClearWFHForDate`.
- `POST /admin/wfh/mark`, `GET /admin/wfh/mark` and `POST /admin/wfh/{id}/unmark` are
  **removed**, along with `handleAdminMarkWFH`, `handleAdminMarkWFHUnmark`, the
  `MarkWFH` service method and the `wfh_mark.html` template. One write path instead
  of two; the set form's default date keeps the quick action.
- The admin page's per-row action becomes clear (it posts member and date). The
  id-based withdraw goes with it — see the decision above.
- The "Mark member WFH" link on the admin page (`templates/wfh_manage.html:53`) is
  replaced by the set form.

**Authorization.** Both routes live in the existing `safeRequireAdmin` group and carry
the same CSRF protection as the other admin POSTs. The handlers also check the context
themselves, in the pattern of `internal/web/leave_handlers.go`: a missing session is a
**401**, and an actor who is not an admin is a **403**. (`mustGetUser` panics on a
missing session, so it cannot be used here; the security contract in AGENTS.md asks
for a hard 401.)

Note what the router does on its own: a request with no session is redirected to
`/login` with a 303, and a signed-in non-admin gets a 403 from the middleware. The
in-handler checks are the defence in depth, and the safety-net tests call the handler
directly to see them.

### What the operator sees

On `/admin/wfh`:

```
Set WFH
  Member      [ Ada          v ]
  Date        [ 2026-12-24  ]
  [ Set WFH ]

2026-12-24   Ada Sørensen   WFH (admin)        [ Clear ]
```

A cleared row does **not** vanish from the list: with the window above, a withdrawn row
stays listed with its "Withdrawn" tag until it falls out of the window.

## The travelling employee

An employee who travels but keeps working is on-site nowhere and remote everywhere: the
dashboard, the presence snapshot and the team's view of who covers support must all say
WFH for the days of the trip. Nothing in the rota knows about travel, so the admin
says it.

That is what this feature is for, and it is why the set takes a **range** rather than a
single date: a trip is consecutive days, and setting them one form at a time is five
submissions for a five-day trip. The range skips the weekends and the holidays inside
it — they are not working days, and a trip spans them.

The quota does not stand in the way. It is the member's own entitlement, and it is
checked where the *member* asks for something; the admin is recording what happened,
so the admin's set is never refused by the quota. The days still count afterwards, so
the quota shows the truth.

And once set, the days stay set: a leave approval cannot withdraw them (the leave
floor skips the admin-marked rows), and the settlement never touches an approved row.

## The admin list

`filterAdminActionable` is replaced by a window filter:

- the rows come from `GetWFHRequestsByDateRange` over `[today − 90 days, today + 90
  days]`, so the database read is bounded rather than "every row ever";
- every state is shown — approved, pending, denied, cancelled, withdrawn — because the
  dead rows are the ones an admin needs to find;
- the **healthy recurring rows** (approved *and* recurring) stay hidden. They are the
  member's contractual days, there are many of them, and the team page is where the
  contract belongs. A recurring row in any other state — withdrawn, denied — **is**
  shown, because that is the dead row the motivating case is about.

The page's existing pinning test (`internal/web/wfh_handlers_test.go:353`) changes
with the filter.

## Tests

Service (`internal/wfh/service_test.go`):

- **the quota does not block the admin**: a member whose quota is exhausted can still
  be set by the admin, and the admin-set day counts towards the quota afterwards;
- **a range**: a range over a weekend sets the working days only; a range of one day
  behaves like the single-day path; a range longer than 90 days is refused; a range
  over a holiday skips the holiday;
- set with no row → an approved, admin-marked row exists, with `origin='ad_hoc'`;
- set over a withdrawn row → approved, `withdrawn_by`/`withdrawn_at` cleared,
  `is_admin_marked` set, the actor recorded, `origin='ad_hoc'`;
- set over a denied row and over a pending row → approved;
- set over a recurring withdrawn row → approved **and** `is_recurring` still 1;
- set over an approved row → `ErrWFHDuplicateRequest`;
- set on a weekend → `ErrWFHOnWeekend`; set on a holiday → `ErrWFHOnHoliday`; set for
  an unknown member → `ErrWFHMemberNotFound`;
- clear → withdrawn with the actor recorded; clear with no row → `ErrWFHNotFound`;
- clear over a withdrawn or denied row → the row stays withdrawn, no error;
- both actions notify the member, with the actor's name;
- the leave floor's withdrawal query no longer picks an admin-marked row.

Handler (`internal/web/wfh_handlers_test.go`):

- the form-body path: an admin sets WFH for a future date, and the row is approved;
- the **raw-HTTP safety net** (the pattern in `internal/web/leave_handlers_test.go`),
  calling the handler directly: no session in the context → **401** and no row
  written; a signed-in non-admin → **403** and no row written; a crafted `member_id`
  for a member that does not exist → refused and no row written;
- a clear through the form withdraws the row and frees the quota slot;
- the existing mark/unmark tests are replaced by the set/clear tests (the mark's own
  tests in `internal/wfh/service_test.go` move with the method).

Also: `internal/web/csrf_template_test.go` lists the templates that carry a CSRF
token; if `wfh_mark.html` is deleted, that list changes.

Integration:

- after an admin sets WFH for a date, the dashboard matrix
  (`internal/web/dashboard_matrix.go:289`), the leave guidance
  (`internal/web/leave_guidance.go:81`) and the quota
  (`internal/wfh/service.go:494`) all see the member as WFH on that date;
- after an admin clears it, the member is on-site again and the quota slot is free.

## Documentation

- `README.md` — the features list gains the admin action, and the route list (README.md:557)
  loses `mark` and `unmark` and gains `set` and `clear`.
- `docs/ASSIGNED_WFH.md` — the admin surface gains the set and clear actions.

**Not `internal/web/templates/help.html`'s configuration table** — the in-app help page
has no configuration table, and `internal/web/help_handler.go` states the policy: it is
"intentionally minimal: no env-var tables, no configuration, no operational detail —
the audience is end-users of the system, not operators". Its WFH section is
member-facing, and this feature changes nothing a member sees. (The AGENTS.md
documentation trigger says to extend the help page's config table "if the var surfaces
in /help" — nothing here surfaces there.)

## Risks

- Resurrecting a withdrawn row changes what the member sees in their own history: the
  row's `withdrawn_at` is cleared, so the audit trail of the original withdrawal is
  gone. The `marked_by`/`marked_at` columns carry the new truth — who set it and when —
  but the original withdrawal's timestamp does not survive. Accepting that is the price
  of one row per (member, date); the alternative is a second table.
- The `UNIQUE(member_id, date)` constraint means a member can hold only one WFH row per
  date. An admin cannot record "half a day WFH" — out of scope.
- An admin-set day survives a leave approval, but can push the team below the on-site
  floor. That is the admin's call, and it is the same bargain the existing admin mark
  makes.
- `origin='ad_hoc'` on a resurrected picker-assigned row means the row no longer
  remembers that the picker chose it. `is_admin_marked` and `marked_by` say who last
  touched it.
