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

## Decisions

| Decision | Choice | Why |
|---|---|---|
| Storage | A `significant_dates` table | Runtime management without a deploy, and the items are data, not configuration. |
| Recurrence | `yearly` and one-shot | The operator's choice. A yearly item re-occurs on the same month-day without being edited again. |
| Visibility | The date becomes visible `lead_days` before it falls due and disappears once it has passed | A deadline that appears on the day it is due is a deadline that is missed. |
| The default lead | 7 days, from the environment variable `SIGNIFICANT_DATES_AHEAD_DAYS` | The operator's default; a per-item override covers a deadline that needs a longer run-up. |
| Surfaces | Dashboard, leave-proposal form, leave requests list, calendar feed | The operator named all four. One list, one rendering, four places. |
| The calendar feed | Every occurrence inside the feed window, not only the "visible" ones | A calendar is a forward-looking surface: a deadline three weeks out belongs in it even when the banner has not appeared yet. |
| Templates | One shared block, rendered on three pages | No new partials convention; the templates all share one namespace. |

## Design

### The table

Migration `000036_significant_dates.up.sql` (and the matching `.down.sql`), mirrored in
`internal/database/sqlc/schema.sql`:

```sql
CREATE TABLE IF NOT EXISTS significant_dates (
    id          TEXT PRIMARY KEY,
    title       TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    date        TEXT NOT NULL,
    recurrence  TEXT NOT NULL DEFAULT 'none' CHECK (recurrence IN ('none', 'yearly')),
    kind        TEXT NOT NULL DEFAULT 'deadline' CHECK (kind IN ('deadline', 'note')),
    lead_days   INTEGER,
    created_by  TEXT REFERENCES users(id),
    created_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_significant_dates_date ON significant_dates(date);
```

- `date` is the occurrence date for a one-shot item, and the first occurrence for a
  yearly one. The format is the project's date format, `2006-01-02`.
- `recurrence` is `none` or `yearly`.
- `kind` is `deadline` or `note`. It is a label, not a rule: nothing in the system
  behaves differently because of it.
- `lead_days` is `NULL` when the item uses the global default.
- `created_by` references `users(id)`, like the other audit columns.

The sqlc queries live in a new file `internal/database/sqlc/queries/significant_dates.sql`
and are generated with `sqlc generate`. New queries go at the **end** of their file —
inserting one earlier breaks sqlc's re-parse of the `sqlc.arg` queries below it.

### The service

New package `internal/significantdates`:

```go
// SignificantDate is one stored item.
type SignificantDate struct {
    ID, Title, Description string
    Date                   string // "2006-01-02"
    Recurrence, Kind       string
    LeadDays               *int
    CreatedBy              *string
    CreatedAt              time.Time
}

// Occurrence is a concrete date an item falls on. A yearly item has
// one occurrence per year; the service works out which one is current.
type Occurrence struct {
    SignificantDate
    Date string // the occurrence's own date
}

type Service struct { /* db, aheadDays */ }

func LoadConfigFromEnv() int                                   // SIGNIFICANT_DATES_AHEAD_DAYS, default 7
func NewService(db *database.DB, aheadDays int) *Service
func (s *Service) List(ctx context.Context) ([]SignificantDate, error)      // every item: the admin page
func (s *Service) Visible(ctx context.Context, now time.Time) ([]Occurrence, error) // what people see
func (s *Service) Create(ctx context.Context, d SignificantDate, actorUserID string) (SignificantDate, error)
func (s *Service) Update(ctx context.Context, d SignificantDate, actorUserID string) error
func (s *Service) Delete(ctx context.Context, id string) error
```

**Occurrence and visibility.** For a one-shot item the occurrence is its own date. For
a yearly item the occurrence is the same month-day in the year that makes it current:
the item falls due on 15 December every year, so on 20 December 2026 the current
occurrence is 15 December 2027 (the 2026 one has passed). A yearly item whose date is
29 February has no occurrence in a year that is not a leap year; that year is skipped.

An occurrence is **visible** when `now` is on or after `occurrence − lead_days` and on
or before `occurrence`. `lead_days` is the item's own value when it has one, and the
service's default otherwise.

`Visible` returns the visible occurrences, soonest first. It is the single query the
three web surfaces share.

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

**The dashboard.** `internal/web/dashboard_data.go` fills `data["SignificantDates"]`
with `service.Visible(ctx, now)`; `dashboard.html` renders the block. The dashboard
already asks the holiday service and the WFH service for their state, so one more
lookup fits the pattern.

**The leave-proposal form.** `leave_report.html` renders the same block above the date
fields, so a colleague about to propose leave sees the deadline for that period.

**The leave requests list.** `leave_requests.html` renders the block above the table.

**The calendar feed.** `internal/calendar/ical.go` gains:

- `SupportCalendarOptions.SignificantDates []CalendarSignificantDate` — the occurrences
  that fall inside the feed's window;
- `ICalGenerator.AddSignificantDate(title, description string, date time.Time) error` —
  an all-day VEVENT. The title and the description are operator-authored, so there is
  **no** template override for this event type (unlike support, leave, holiday, WFH and
  birthday events, whose text is generated by the app);
- the handler that builds `SupportCalendarOptions` fills the slice, the same way it
  fills `Birthdays`.

A yearly item is expanded across the feed window, so a December deadline appears in
every December's feed without anyone editing it.

**The admin page.** A new template `internal/web/templates/significant_dates.html`
(the page part, alongside the shared block) at `GET /admin/dates`, with the create,
edit and delete forms. The routes join the existing admin group in
`internal/web/routes.go`:

```
GET  /admin/dates          the page
POST /admin/dates          create
POST /admin/dates/{id}     update
POST /admin/dates/{id}/delete  delete
```

The admin page lists **every** item, not only the visible ones — an item whose deadline
has passed must still be findable and editable.

### Wiring

`internal/web/handler.go` gains a `significantDates *significantdates.Service` field;
the service is constructed in `cmd/root.go` and in `internal/api/server.go` beside the
holiday and WFH services, with `aheadDays` from `LoadConfigFromEnv()`.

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
  and hidden the day before.

Web (`internal/web/significant_dates_test.go`):

- the admin page lists every item, including one whose date has passed;
- creating, editing and deleting an item through the forms;
- the raw-HTTP safety net (the pattern in `internal/web/leave_handlers_test.go`): a
  request without a session is refused with 401 and no row is written; a non-admin's
  request is refused and no row is written; a crafted body cannot write an item that
  the admin page would not have written;
- the dashboard, the leave-proposal form and the leave requests list all render the
  visible items, and none of them renders an item that is not visible.

Calendar (`internal/calendar/ical_test.go`):

- the feed carries an all-day VEVENT for an occurrence inside the window;
- a yearly item appears in next year's feed without being edited;
- an item outside the window does not appear.

## Documentation

- `README.md` — the features list gains the significant dates; the configuration table
  gains `SIGNIFICANT_DATES_AHEAD_DAYS`.
- `internal/web/templates/help.html` — a paragraph for colleagues ("dates that matter
  are shown on your dashboard, on the leave form and in your calendar") and a row in
  the admin section for the config table.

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
