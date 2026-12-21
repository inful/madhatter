# Significant dates

Some dates matter at this workplace and are in no calendar the system knows about:
the deadline for proposing leave for a given period, the day the office closes for
maintenance, the day a conference starts. They used to live in someone's head — and
the people who needed them were the ones who did not have them.

**Significant dates** put them where people act on them, and let an admin manage
them without a release.

- Users: where the dates show up, and what "visible" means.
- Admins: how to add, edit and remove them.
- Operators: the schema, the config, and the two questions the service answers.

## The dates

A significant date has a title, an optional description, a date, and a recurrence:

| Field | Meaning |
| --- | --- |
| Title | What the date is. "Leave deadline for the January period". |
| Description | Optional extra line. "Ask before this day to have your leave considered." |
| Date | The day it falls on. For a yearly date this is its **first** occurrence. |
| Recurrence | `none` (once) or `yearly` (the same month-day every year). |
| Lead days | How many days before it falls due it becomes visible. Empty = the global default. |

### Recurrence

A yearly date re-occurs on the same month-day every year without being edited
again. An item dated 15 December 2026 recurs on 15 December 2027, 2028 and so on.
The year stored on the row is the first occurrence; the admin page shows the date
the admin typed.

29 February has no occurrence in a year that is not a leap year, and that year is
simply skipped — the next occurrence is the next leap year's 29 February.

### Visibility

A date becomes visible `lead days` before it falls due and disappears once it has
passed. The comparison is on **UTC dates**, not instants: the app's day is the UTC
day, so a deadline stays visible through the end of its due day rather than until
midnight on it.

The default lead time is 7 days (`SIGNIFICANT_DATES_AHEAD_DAYS`). An item's own lead
time overrides it — a deadline that needs a longer run-up gets one.

### Where the dates show up

| Surface | What it shows |
| --- | --- |
| The dashboard | The dates that are due soon. |
| The leave-request form | The same list — this is where a colleague acts on a leave deadline. Both render paths carry it: the form as it loads, and the form again after a refused request. |
| The leave requests list | The same list. |
| The calendar feed | Every occurrence inside the feed's own window, lead time or not: the member's rota feed (90 days) and the API feed (30 days) each ask for their own window. |

A calendar is a forward-looking surface, so a deadline three weeks out belongs in
it even when the banner has not appeared yet.

When nothing is due, none of the pages renders the block at all.

## The admin page

`/admin/dates` lists **every** date, including the ones whose date has passed — an
item whose deadline is over must stay findable and editable. Each item carries a
form to change its title, description, date, recurrence and lead time, and a button
to delete it.

The page is admin-only: a signed-in non-admin gets a 403, and a request without a
session gets a 401. The creator of an item is the admin who added or last edited
it; it never comes from the form.

A bad value is refused with a 400 and nothing is written: an empty title, a
malformed date, a negative lead time, an unknown recurrence. The database's CHECK
constraints are the last line, not the first.

## Configuration

| Variable | Default | Notes |
| --- | --- | --- |
| `SIGNIFICANT_DATES_AHEAD_DAYS` | `7` | How many days before a significant date it becomes visible. An item's own lead time overrides it. |

## The two questions the service answers

`internal/significantdates` is the whole feature:

- `Visible(now)` — the occurrences that are due soon. The pages ask this; it is the
  single query the three pages share.
- `OccurrencesInRange(from, to)` — every occurrence between two dates, lead window
  or not. The calendar feed asks this, with its own window.

Both compare UTC dates. `Visible` returns the occurrences soonest first.

## The schema

Migration `000036_significant_dates.up.sql` creates the table:

```sql
CREATE TABLE IF NOT EXISTS significant_dates (
    id          TEXT PRIMARY KEY,
    title       TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    date        DATE NOT NULL,
    recurrence  TEXT NOT NULL DEFAULT 'none' CHECK (recurrence IN ('none', 'yearly')),
    lead_days   INTEGER,
    created_by  TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
```

`lead_days` is NULL when the item uses the global default. `created_by` points at a
user with `ON DELETE SET NULL`, like the other audit columns: a deleted user must
not fail the delete.

The queries live in `internal/database/sqlc/queries/significant_dates.sql` and the
wrapper methods on `*database.DB` in `internal/database/significant_dates.go`.

## The known limit

**The list is only as good as its keeper.** There is no automatic source of truth
for a leave deadline: an admin has to enter it. A yearly date means the entry is
made once, which is the main protection — but if the workplace moves the deadline,
someone has to edit the row. The system cannot know.
