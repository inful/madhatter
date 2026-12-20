# Working days that the holiday feed calls holidays

**Date:** 2026-12-20
**Status:** draft — waiting for review
**Issue:** (created alongside this document)

## Intent

At this workplace, 24 and 31 December are working days (08:00–12:00). The public
holiday iCal feed lists them as national holidays, so MadHatter treats them as closed:
the rota creates no duty row, the ICS feed emits an "Office Closed" event, WFH requests
are refused, and the dashboard shows a holiday badge. Two working days disappear from
the calendar.

The operator needs a maintained list of dates that are working days even though a feed
calls them holidays.

## Goals

- A date on the list behaves like an ordinary working day everywhere, from one filter.
- The list lives outside the code, so a new year needs no release.
- The common case — the same date every year — needs one entry, not one per year.

## Non-goals

- **Half-day modelling.** A shortened working day (08:00–12:00) is not modelled. The rota
  has no notion of a partial day and the calendar's assignment events carry no times.
  The December dates are treated as ordinary working days. The operator asked for exactly
  this: the problem is that the dates do not show up in the calendar at all, not that
  they show up for the wrong number of hours.
- A second holiday taxonomy (working days vs holidays) in the data model.
- Editing the list from the web UI.
- Changing what the feed delivers. The feed stays the source of truth for holidays; the
  list only carves out exceptions.
- **Overriding weekends.** Every consumer checks the weekend independently of the
  holiday set (`ShouldSkipDate` is "weekend OR holiday"; the rota engine and the
  dashboard each call `dates.IsWeekend` themselves). A listed date that falls on a
  weekend stays a weekend. The list overrides *holidays*, and nothing else.

## Decisions

| Decision | Choice | Why |
|---|---|---|
| Where the list lives | The environment variable `HOLIDAY_WORKING_DATES` | It sits next to the existing `HOLIDAY_URLS`. No migration, no admin screen, no schema. The operator changes it and restarts the container. |
| Entry format | `MM-DD` (every year) or `YYYY-MM-DD` (one-off), comma separated | The December case is the same every year, so one entry covers every year and the list never needs editing. |
| Where the filter applies | The holiday store's merged view | One filter. Every public accessor on the store (`IsHoliday`, `GetHoliday`, `GetAllHolidays`, `GetUpcomingHolidays`, `GetCount`) reads that merged map, so the rota, the calendar, the WFH service and the dashboard cannot disagree. |
| How the store learns the list | `Store.SetWorkingDates(WorkingDates)`, not a constructor argument | `NewStore()` is called from about fifteen places in `internal/holiday/*_test.go`. A setter keeps every one of them working; a constructor change would touch all of them for no gain. |
| Invalid entries | Logged and skipped | A typo must not stop the app from booting. |
| Changing the list | Needs a container restart | Accepted. A config file would avoid the restart; that is the step up if it becomes painful, and it does not touch the filter. |
| Observability | The parsed list is logged once at startup | The effect is observable where it matters: the date gets a duty row and no "Office Closed" event. Adding the list to the public `/api/v1/holidays/status` payload would change the API contract to show the configuration, which is not the same thing as showing the effect. |

## Design

### The list

New file `internal/holiday/working_dates.go`:

```go
// WorkingDates is the set of dates the operator has declared to be
// working days even though a holiday feed lists them as holidays.
type WorkingDates struct {
    months map[time.Month]map[int]bool // MM-DD entries: every year
    exact  map[string]bool             // YYYY-MM-DD entries: that date only
}

func ParseWorkingDates(raw string) WorkingDates     // invalid entries are logged and skipped
func WorkingDatesFromEnv() WorkingDates             // reads HOLIDAY_WORKING_DATES
func (w WorkingDates) Contains(date time.Time) bool // exact match, or month-day match
func (w WorkingDates) Len() int
func (w WorkingDates) String() string               // for the startup log
```

`Contains` is true when the date's `YYYY-MM-DD` form is on the list, or when its `MM-DD`
form is on the list. An `MM-DD` entry therefore matches that day in every year.

### Where the filter applies

`internal/holiday/store.go`:

- `Store` gains a `working WorkingDates` field and a `SetWorkingDates(WorkingDates)`
  method that locks, stores the set and rebuilds the merged view.
- `rebuildLocked()` — the single place where the feeds are merged into the holiday set —
  skips any date the working set contains. The merged set therefore never holds a date
  the operator has declared a working day, and every reader of the merged map is
  correct at once.

`internal/holiday/service.go`:

- `NewService` builds the set from the environment, hands it to the store, and logs it
  once: `holiday working dates: 12-24, 12-31 (2 entries)`. An empty list logs nothing
  and changes nothing.

Nothing else changes. `Service.IsHoliday`, `Service.ShouldSkipDate`,
`Service.GetSkipReason`, `db.IsHoliday` (the checker the WFH service calls) and the
calendar's `HolidayLookup` (built on `Service.GetHoliday`) all read the merged set, so
a listed date:

- gets a duty row from the rota, like any other working day;
- produces no "Office Closed" event in the ICS feed;
- accepts WFH requests and admin WFH marks;
- shows no holiday badge on the dashboard.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `HOLIDAY_WORKING_DATES` | empty | Comma-separated dates that are working days even when a holiday feed lists them. `MM-DD` applies to every year; `YYYY-MM-DD` to that date only. |

An empty value (the default) changes nothing: the store keeps every holiday the feed
delivers.

## Operational note: the rotation shifts

The rota counts working days *through* the holiday checker (`workingDaysBetween`), and
the R1 rotation is anchored on the persisted state, which sits about two weeks in the
future. A date that becomes a working day inside the already-generated window is
therefore backfilled by walking backwards from that anchor, and `GenerateMissingDays`
preserves the rows that were computed under the old holiday set. The day gets a duty
row, but the member on it is not necessarily the one the forward sequence would pick,
and the rows written after the change point land a different number of slots round
than the preserved rows.

So: **after changing the list, the operator may want to regenerate the schedule** if
the rotation should be recomputed from that date. This belongs in the documentation for
the variable.

## Tests

- `internal/holiday/working_dates_test.go` — parsing (`MM-DD`, `YYYY-MM-DD`, mixed,
  surrounding whitespace, empty string); invalid entries are skipped and do not fail
  the parse; `Contains` for both forms; an `MM-DD` entry matches the same day in a
  different year; an exact entry does not match other years.
- `internal/holiday/feed_isolation_test.go` (the store's existing test file — there is
  no `store_test.go`) — a feed that lists a working date: the merged set does not hold
  it, the other holidays from the same feed survive, and `GetCount` reflects the drop.
- `internal/rota/engine_test.go` — integration: a duty row is created for a date the
  feed calls a holiday when the date is on the working list.
- `internal/calendar/ical_test.go` — no "Office Closed" event for a working date; the
  event is still emitted for a date that is not on the list. (The calendar test cannot
  use `web.NewHolidayLookup` — `internal/web` imports `internal/calendar`, so that
  would be an import cycle. It imports `internal/holiday` directly and writes its own
  small adapter over the `HolidayLookup` interface. `Store.UpdateFeed` is exported, so
  the test can seed a store with a feed and a `WorkingDates` built through
  `ParseWorkingDates`.)

## Documentation

- `README.md` — the configuration table gains `HOLIDAY_WORKING_DATES` (default and
  meaning).
- `docs/HOLIDAY_IMPLEMENTATION.md` — its "Environment Variables" section gains the same
  variable, and the note about regenerating the schedule after a change.

**Not `internal/web/templates/help.html`.** The in-app help page has no configuration
table, and `internal/web/help_handler.go` states the policy explicitly: the page is
"intentionally minimal: no env-var tables, no configuration, no operational detail —
the audience is end-users of the system, not operators. Configuration surfaces live in
the README and the docs/ folder." This variable is operator configuration, so it goes
in the operator-facing documents. (The AGENTS.md documentation trigger says to extend
the help page's config table "if the var surfaces in /help" — it does not.)

## Risks

- The list is global: every feed's holiday on a listed date is dropped, including one
  the workplace really does observe. That is the intent — the operator is declaring the
  date a working day — but it is a blunt instrument. There are no per-feed exceptions.
- A month-day entry also matches a year in which that date is not a holiday at all. The
  filter is then a no-op, which is harmless.
- Changing the list needs a container restart, and the rota's rotation may shift (see
  the operational note above).
