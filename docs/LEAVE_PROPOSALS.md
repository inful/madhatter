# Leave proposals

Leave used to be a fact: you reported a range, the rota engine assigned a cover, and the day
was gone. Planning a holiday months ahead meant editing a Gantt chart in a GitLab issue.

Now a reported range is a **request**. It waits for an admin, who decides it with the
on-site numbers in front of them, and everyone can see every request on one shared page.

- Users: how to ask for leave, and what the chart means.
- Admins: what the guidance says, and what happens when you approve.
- Operators: the schema, the config, and the queries that answer "what is still undecided?".

## The flow

```
request ──► queue ──approve──► leave + cover
   │            │
   │            └──decline (reason)──► declined
   └──withdraw──► withdrawn
```

1. **Request.** Any employee files a request for a date range, up to `LEAVE_PLANNING_MONTHS`
   ahead (default 12 months). The form shows the on-site impact of the requested days
   before you send it.
2. **Visible to everyone.** Every request — pending ones included — appears on the planning
   requests page `/leave/requests`, so the team can coordinate without a spreadsheet.
3. **Decision.** An admin works through `/admin/leave/queue`. Each request carries the
   on-site guidance for its days. Nothing is auto-approved: every request waits for a
   human, including one that starts tomorrow.
4. **Approval.** Approving writes the leave and the cover assignments in one transaction.
   Declining stores the reason and emails the proposer.

## The guidance

For each business day of the requested range (weekends and public holidays are skipped —
nobody is on site then):

```
onSite(d)    = active members
             − permanently-remote members
             − members on approved leave
             − members on approved WFH

floor        = max(WFH_MIN_ONSITE_ABSOLUTE, ceil(active × WFH_MIN_ONSITE_PERCENTAGE / 100))

after(d)     = onSite(d) − 1   (if the requester is on site that day)
pending(d)   = other members with a pending request covering that day
```

| Verdict | Meaning |
|---|---|
| `ok` | The day stays at or above the floor, even with every pending request applied. |
| `warn` | This request on its own fits, but the other pending requests would push the day under the floor. |
| `below-floor` | This request on its own would push the day under the floor. |

The guidance is **advisory**. An admin can approve a request that leaves the day short —
sometimes that is the right call, and the person deciding is the one who knows the team.

The **range rules** are not advisory. A request whose range they refuse — one that sat in
the queue while the planning horizon moved — cannot be approved: the Approve button is off
and the card says why. The approval checks the rules again when it is made, so the queue
never offers a button that answers with a conflict.

The floor comes from the WFH configuration (`WFH_MIN_ONSITE_PERCENTAGE`,
`WFH_MIN_ONSITE_ABSOLUTE`), so the leave guidance and the WFH settlement always agree.

## What approving does

1. The proposal and a new `leave_records` row are written in one transaction, with the
   proposal id kept on the leave row (`leave_records.source_proposal_id`). The cover
   assignments happen after that transaction commits.
2. The rota engine assigns the covers, exactly as it does for any leave.
   - A leave **inside** the generated 14-day schedule window gets its cover right away.
   - A leave **further ahead** gets no cover yet: the date has no rota assignment that far
     out, so there is nothing to cover. When the date enters the schedule window, the
     normal schedule generation assigns the cover — no extra job runs.
3. If approving the request would leave the team below the floor, the **conflicting WFH
   days are withdrawn**: the requester's own WFH day first (they are on leave), then other
   members' approved WFH on that day, most recently granted first, until the floor holds.
   The affected members are emailed. A day with no WFH to withdraw simply stays short.
   Past days are never touched. A seat-cap-assigned or swapped WFH row is never withdrawn
   by this path — those move through the reassign flow, which keeps the seat cap intact.
   The leavee's own voluntary WFH is withdrawn, which frees their quota slot too.
   The WFH of a member who never comes on site is **never** withdrawn, neither their own
   nor anyone else's: they are not in the office to begin with, so their day frees no seat,
   and their working pattern is not the leave path's to change. When that leaves the day
   short, it stays short — which is what the guidance showed the admin.

## The schema

`leave_proposals` holds the intent; `leave_records` holds the reality.

| Column | Notes |
|---|---|
| `id` | uuid |
| `member_id` | the team member the request is for |
| `start_date`, `end_date` | the requested range, inclusive |
| `leave_type` | `leave` or `conference` |
| `status` | `proposed` → `approved` / `denied` / `cancelled` |
| `created_by` | the user who filed the request (an admin can file one for another member) |
| `decided_by`, `decided_at` | who decided it and when |
| `denial_reason` | the admin's explanation on a decline (at most 500 characters) |

`leave_records.source_proposal_id` points back at the request that created the leave, so
the audit trail survives the request being decided.

## Configuration

| Variable | Default | Notes |
|---|---|---|
| `LEAVE_PLANNING_MONTHS` | `12` | How far ahead leave may be requested. Admins may still file a request for a date that has already passed (backfilling an absence); everyone else may not. |

The on-site floor is the WFH one: `WFH_MIN_ONSITE_PERCENTAGE` (default 50) and
`WFH_MIN_ONSITE_ABSOLUTE` (default 1).

A request may not run for longer than a year (`rota.MaxScheduleRangeDays`, the same bound
the schedule generator uses). The engine assigns a cover for every working day of an
absence, so a request that runs until 2099 is 73,000 covers: the bound is what keeps one
form submission from becoming a year of rota work.

## Routes

| Method | Path | Who | What |
|---|---|---|---|
| `GET` | `/leave/planning` | any member | Retired: redirects to `/leave/requests` (a `?month=` link lands on the month view) |
| `GET` | `/leave/requests` | any member | Every request at once — pending, approved, declined and withdrawn — with a status filter (`?status=`) and the leave Gantt chart (`?zoom=day\|week\|month\|quarter`, default `week`; an unrecognised value shows the week view) |
| `GET` | `/leave/impact` | any member | The on-site impact strip for a range |
| `GET` | `/leave/report` | any member | The request form |
| `POST` | `/leave/report` | any member | File a request |
| `POST` | `/leave/proposals/{id}/cancel` | owner or admin | Withdraw a request that has not been decided |
| `GET` | `/admin/leave/queue` | admin | The pending requests with their guidance and the leave Gantt chart (`?zoom=day\|week\|month\|quarter`, default `week`; an unrecognised value shows the week view) |
| `POST` | `/leave/proposals/{id}/approve` | admin | Approve a request (creates the leave and its covers) |
| `POST` | `/leave/proposals/{id}/deny` | admin | Decline a request (stores the reason) |
| `POST` | `/api/v1/leave` | any member | File a request over the API (returns `proposal_id`) |
| `GET` | `/api/v1/leave/proposals` | any member | The caller's own requests, whatever became of them |
| `POST` | `/api/v1/leave/proposals/{id}/cancel` | the owner, or an admin | Withdraw a request that is still waiting for a decision |

## The requests page

`/leave/requests` lists the team's requests, newest first, with a status filter. It is open
to everyone, because the requests page already shows the whole team's requests.

The list starts a year back; `?from=YYYY-MM-DD` moves the window's start for older ones.
A request that has been decided and whose absence is gone from the file is pruned with it,
so the two histories agree about what "past" means. A request still waiting for a decision
is kept whatever its date.

One thing is deliberately not shown to everyone: the admin's reason for a decline. It was
written for the requester, so a colleague sees the shape of the request — who, which days,
what status, who decided it — and not the wording.

## The leave Gantt

Above the list — and above the approval queue — is a chart of the whole planning horizon.
It is the same data drawn wider: the same team, the same leave, the same day
states and the same on-site floor, seen across the whole horizon instead of one month at a
time.

* One lane per team member, one column per day, week, month or quarter, chosen by the
  reader from the buttons above the chart (`?zoom=`, default `week`; an unrecognised
  value shows the week view). The window is always the whole planning horizon; zooming
  changes the resolution, not the span. The chart counts the days the team works — weekends
  and public holidays are not days on it — and a column is as wide as the working days it
  covers.
* The header has two lines. The top line names the period above each column — the ISO week
  number (`W51`), the full month name, the quarter (`Q4`) or the year — and the lower line
  is the column's own label (a day, an ISO week number such as `W51`, a short month name,
  or `Q4`), with the on-site and pending counts under it. Where there is another level in
  that direction the label is a link that changes the resolution and carries a fragment
  (`?zoom=week#gantt-week-2026-12-14`), so the chart scrolls to the same place in the new
  resolution and the reader keeps their place. At the day level the day label is plain text; at
  the quarter level the year is plain text.
* The on-site number in the lower line of each column's header is the smallest on-site
  headcount of those days.
* A bar per request — dashed amber while nobody has decided, green once approved, grey for
  a declined or withdrawn request — and a bar per approved leave, conference and WFH day.
* A column marked in red is one the requests waiting for a decision would take under the floor.
  The guidance is still advisory; the chart only says what approving them would do.

On `/leave/requests` a bar links to the request's row in the list below it. On
`/admin/leave/queue` it links to the request's card, where the approve and decline actions
are. The bars follow the status filter: with `?status=proposed` the chart shows the requests
waiting for a decision and the absences around them, and nothing else. The chosen resolution
stays in the URL, so filtering and approving or declining a request return to the same view.

## Ops queries

**What is still waiting for a decision?**

```sql
SELECT member_id, start_date, end_date, created_at
FROM leave_proposals
WHERE status = 'proposed'
ORDER BY start_date;
```

**Which requests would push a day under the floor?** The floor depends on the team size and
the WFH configuration, so this is best read off the queue page, which computes it. For a
quick count of how contested the near term is:

```sql
SELECT start_date, COUNT(*) AS requests
FROM leave_proposals
WHERE status = 'proposed'
GROUP BY start_date
ORDER BY start_date;
```

**Who was asked to cover what?** `rota_assignments` with `is_cover = 1` — the same rows the
dashboard matrix shows.

**Did an approval move the cover rotation?** `cover_rotation_state` holds the last cover
slot. It only moves for a leave inside the schedule window; a far-future approval leaves it
alone.

## Notes

- A request is never auto-approved, and never auto-declined.
- The sick-leave path (`/leave/report-sick`) does not use the request flow: the person is
  already away, and the day is already short.
- The admin API paths write leave directly — an admin's decision is its own approval.
- Proposed leave does not appear in the calendar feeds. Only approved leave does.
