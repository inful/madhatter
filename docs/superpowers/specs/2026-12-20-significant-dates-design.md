# Significant dates ("zombielines") — workplace dates people must not miss

**Date:** 2026-12-20
**Status:** draft — waiting for review
**Issue:** (created alongside this document)

## Intent

Some dates matter at this workplace and are not in any calendar the system knows about:
the deadline for proposing leave for a given period, the day the office closes for
maintenance, the day a conference starts. Today they live in someone's head, and the
people who need them are the ones who do not have them.

They need to be visible where people make decisions, and manageable without a code
change.

## Goals

- Significant dates are visible in every place a colleague might act on one: the
  dashboard, the leave-proposal form, the leave requests list, and the calendar feed.
- An admin adds, edits and removes them at runtime — no release, no redeploy.
- A date that repeats every year (the leave deadline for the January period) needs one
  entry, not one per year.
- A date shows up in good time: a deadline becomes visible a configurable number of
  days before it falls due, and disappears once it has passed.

## Non-goals

- A general task or reminder system. These are dates, not tasks; there is no
  completion state, no assignee, no escalation.
- Recurrence beyond yearly and one-shot. A full RRULE is a lot of machinery for a
  handful of dates a year.
- Editing the list without an admin login.
- An API or a CLI for significant dates. The web admin page is the whole surface.
- **A "kind" column.** A deadline and a note behave identically, so a column that
  nothing reads is a column nobody maintains. Dropped.

## Decisions

| Decision | Choice | Why |
|---|---|---|
| Storage | A `significant_dates` table | Runtime management without a deploy, and the items are data, not configuration. |
| Recurrence | `yearly` and one-shot | The operator's choice. A yearly item re-occurs on the same month-day without being edited again. |
| Visibility | The date becomes visible `lead_days` before it falls due and disappears once it has passed | A deadline that appears on the day it is due is a deadline that is missed. |
| The default lead | 7 days, from the environment variable `SIGNIFICANT_DATES_AHEAD_DAYS` | The operator's default; a per-item override covers a deadline that needs a longer run-up. |
| Two ways to ask for dates | `Visible(now)` for the pages, `OccurrencesInRange(from, to)` for the feed | The pages show what is due soon; the calendar shows what is coming. A yearly item between its two anniversaries is in neither — correctly, there is nothing to act on. |
| The comparison | On UTC dates, not instants | The app's day is the UTC day. A deadline is visible through the end of its due day, not until midnight on it. |
| The yearly series | Anchored on the month-day; the stored year is the first occurrence | An item dated 15 December recurs on 15 December every year, and the admin page shows the date the admin typed. |
| Surfaces | Dashboard, leave-proposal form, leave requests list, calendar feed | The operator named all four. One list, one rendering, four places. |
| The calendar feed | Every occurrence inside the feed's own window | A calendar is a forward-looking surface: a deadline three weeks out belongs in it even when the banner has not appeared yet. Both the web feed (90 days) and the API feed (30 days) carry them, each asking for its own window. |
| Templates | One shared block, rendered on three pages | No new partials convention; the templates all share one namespace. |
| Wiring | A `SignificantDatesService` field on `web.HandlerConfig`, nil-tolerant | The web handler is built in `internal/api/web_routes.go`, not in `cmd/root.go` — the CLI never builds it. A nil service means "no dates", the way a nil WFH service means "no WFH". |
| The database | Wrapper methods on `*database.DB` over generated sqlc queries | The `internal/database` package is the database layer; the feature goes through it like the others. |
| The admin link | An entry in the admin menu | Without one the page is reachable only by URL. |

## Design

### The table

Migration `000036_significant_dates.up.sql` (and the matching `.down.sql`), mirrored in
`internal/database/sqlc/schema.sql`:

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

CREATE INDEX IF NOT EXISTS idx_significant_dates_date ON significant_dates(date);
```

- `date` is the occurrence date for a one-shot item, and the first occurrence for a
  yearly one. Date columns are `DATE` in this schema, not `TEXT`.
- `recurrence` is `none` or `yearly`.
- `lead_days` is `NULL` when the item uses the global default.
- `created_by` references `users(id)` with `ON DELETE SET NULL`, like the other audit
  columns — a deleted user must not fail the delete.
- The sqlc queries live in a new file `internal/database/sqlc/queries/significant_dates.sql`.
  New queries go at the **end** of their file — inserting one earlier breaks sqlc's
  re-parse of the `sqlc.arg` queries below it. Run `sqlc generate` and commit the
  generated code with the schema change.

### The service

New package `internal/significantdates`:

```go
// SignificantDate is one stored item.
type SignificantDate struct {
    ID, Title, Description string
    Date                   string // "2006-01-02"
    Recurrence             string // "none" or "yearly"
    LeadDays               *int   // nil: the service default applies
    CreatedBy              *string
    CreatedAt              time.Time
}

// Occurrence is a concrete date an item falls on.
type Occurrence struct {
    SignificantDate
    Date string // the occurrence's own date
}

type Service struct { /* db, aheadDays */ }

func LoadConfigFromEnv() int                                   // SIGNIFICANT_DATES_AHEAD_DAYS, default 7
func NewService(db *database.DB, aheadDays int) *Service
func (s *Service) List(ctx context.Context) ([]SignificantDate, error)         // every item: the admin page
func (s *Service) Visible(ctx context.Context, now time.Time) ([]Occurrence, error) // due soon: the pages
func (s *Service) OccurrencesInRange(ctx context.Context, from, to time.Time) ([]Occurrence, error) // the feed
func (s *Service) Create/Update/Delete(ctx context.Context, ...) (...)
```

**Occurrence.** A one-shot item occurs on its own date. A yearly item occurs on the
same month-day every year: on 20 December 2026, an item dated 15 December has its
current occurrence on 15 December **2027** (the 2026 one has passed). A yearly item
dated 29 February has no occurrence in a year that is not a leap year; that year is
skipped.

**Visibility.** An occurrence is visible when today is on or after `occurrence −
lead_days` and on or before `occurrence`, compared as UTC dates. `lead_days` is the
item's own value when it has one, and the service's default otherwise. `Visible`
returns them soonest first — it is the single query the three pages share.

**The feed.** `OccurrencesInRange` returns every occurrence between two dates, lead
window or not. The web feed asks for its 90-day window; the API feed asks for its
30-day one. Each handler asks for its own window, so the generator's window and the
handler's never disagree.

### The surfaces

**A shared block.** `internal/web/templates/significant_dates.html` defines a named
block that the three pages include:

```html
{{define "significant_dates_list"}}
  {{if .SignificantDates}}
  <section class="card significant-dates">
    <h2>Dates that matter</h2>
    <ul>
      {{range .SignificantDates}}
      <li>
        <span class="significant-date-title">{{.Title}}</span>
        <time datetime="{{.Date}}">{{.Date}}</time>
        {{if .Description}}<span class="significant-date-description">{{.Description}}</span>{{end}}
      </li>
      {{end}}
    </ul>
  </section>
  {{end}}
{{end}}
```

All the templates share one namespace (`template.New("base").Funcs(...).ParseFS(...)`
in `internal/web/templates.go`), so one definition serves every page.

**The pages.** One helper fills `data["SignificantDates"]` and every render path calls
it:

- `internal/web/dashboard_data.go` — the dashboard;
- `internal/web/leave_handlers.go` — the leave form (the GET);
- `internal/web/leave_proposal_handlers.go` — the leave form again, on the
  POST-error re-render (a path that is easy to miss, and the block would be silently
  absent there);
- `internal/web/leave_requests.go` — the requests list.

**The calendar feed.** `internal/calendar/ical.go` gains:

- `SupportCalendarOptions.SignificantDates []CalendarSignificantDate` — the
  occurrences that fall inside the feed's window;
- `ICalGenerator.AddSignificantDate(title, description string, date time.Time) error`
  — an all-day VEVENT. The title and the description are operator-authored, so there
  is **no** template override for this event type (unlike support, leave, holiday,
  WFH and birthday events, whose text the app generates);
- the handlers that fill `SupportCalendarOptions` fill the slice, the same way they
  fill `Birthdays`.

The operator's title and description go through `sanitizeICalText` like every other
string that reaches the feed.

**The admin page.** A new template `internal/web/templates/significant_dates.html`
(the page part, alongside the shared block) at `GET /admin/dates`, with the create,
edit and delete forms. The routes join the existing admin group in
`internal/web/routes.go`:

```
GET  /admin/dates              the page
POST /admin/dates              create
POST /admin/dates/{id}         update
POST /admin/dates/{id}/delete  delete
```

The admin page lists **every** item, not only the visible ones — an item whose date
has passed must still be findable and editable. The page template carries the
`_title`, `_content`, `_styles` and `_scripts` blocks the base template renders, and
`/admin/dates` gets an entry in the admin menu.

**Validation.** The handlers validate their own input, and a bad value is a 400: an
empty title, a malformed date, a negative `lead_days`, an unknown `recurrence`. The
database's CHECK constraints are the last line, not the first — an unknown value must
not reach them as a 500. `created_by` comes from the session's user id, never from the
form.

**Authorization.** The admin routes live in the existing `safeRequireAdmin` group and
carry the same CSRF protection as the other admin POSTs. The handlers also check the
context themselves, in the pattern of `internal/web/leave_handlers.go`: a missing
session is a **401**, and an actor who is not an admin is a **403**. (`mustGetUser`
panics on a missing session, so it cannot be used here; the security contract in
AGENTS.md asks for a hard 401.) The safety-net tests call the handler directly —
through the router a session-less POST is a 303 to `/login` and a router-level POST
is refused by the CSRF middleware.

### Wiring

`internal/web/handler.go` gains a `significantDates *significantdates.Service` field,
fed by a new `HandlerConfig.SignificantDatesService`. The service is constructed in
`internal/api/web_routes.go` — where the web handler is built — with `aheadDays` from
`LoadConfigFromEnv()`. A nil service means "no dates", the way a nil WFH service means
"no WFH": the pages render without the block and the feed without the events.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `SIGNIFICANT_DATES_AHEAD_DAYS` | `7` | How many days before a significant date it becomes visible. An item's own lead overrides it. |

## Tests

Service (`internal/significantdates/service_test.go`):

- a one-shot item is visible from its lead window and hidden after it passes;
- a yearly item expands to the same month-day in the next year once the current
  occurrence has passed;
- a yearly item is hidden before its lead window opens;
- an item with its own `lead_days` uses it instead of the default;
- a yearly item on 29 February skips a non-leap year;
- the visibility boundary is exact: an item is visible on the day `occurrence − lead`
  and hidden the day before, and it stays visible through the end of its due day;
- `OccurrencesInRange` returns the occurrences in the range, lead window or not.

Web (`internal/web/significant_dates_test.go`):

- the admin page lists every item, including one whose date has passed;
- creating, editing and deleting an item through the forms;
- a bad value is a 400, and `created_by` comes from the session;
- the **raw-HTTP safety net**, calling the handler directly: no session → **401** and
  no row written, a signed-in non-admin → **403** and no row written, a crafted body
  cannot write an item the admin page would not have written;
- the dashboard, the leave-proposal form (both render paths) and the leave requests
  list all render the visible items, and none of them renders an item that is not
  visible.

Calendar (`internal/calendar/ical_test.go`):

- the feed carries an all-day VEVENT for an occurrence inside the window;
- a yearly item appears in next year's feed without being edited;
- an item outside the window does not appear;
- an operator-authored title is sanitised like every other string in the feed.

## Documentation

- `README.md` — the features list gains the significant dates, and a new
  `#### Significant Dates` section carries the configuration table with
  `SIGNIFICANT_DATES_AHEAD_DAYS`.
- The in-app help page gains nothing: it is for end users, it has no configuration
  table, and its handler states the policy — "no env-var tables, no configuration, no
  operational detail". (The AGENTS.md trigger says to extend the help page's config
  table "if the var surfaces in /help" — it does not.)

## Risks

- **The list is only as good as its keeper.** There is no automatic source of truth
  for a leave deadline; an admin has to enter it. A yearly item means the entry is
  entered once, which is the main protection.
- **The dashboard gains a block that is usually empty.** The block renders only when
  something is visible, so the common case is no change at all — but on a day with a
  deadline, the dashboard is taller.
- **A yearly item's year is fixed in the row.** After 15 December 2026 passes, the item
  shows 15 December 2027 without being edited. If the workplace moves the deadline,
  someone has to edit the row — the system cannot know.
- The `lead_days` column is nullable, and the effective value is the item's value or
  the global default. Two places to look for the number, but only one place to change
  it for a given item.
