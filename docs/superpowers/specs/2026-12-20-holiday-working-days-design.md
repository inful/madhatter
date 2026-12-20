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
- The common case — the same date every year — needs one entry, not one entry per year.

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

## Decisions

| Decision | Choice | Why |
|---|---|---|
| Where the list lives | The environment variable `HOLIDAY_WORKING_DATES` | It sits next to the existing `HOLIDAY_URLS`. No migration, no admin screen, no schema. The operator changes it and restarts the container. |
| Entry format | `MM-DD` (every year) or `YYYY-MM-DD` (one-off), comma separated | The December case is the same every year, so one entry covers every year and the list never needs editing. |
| Where the filter applies | The holiday store's merged view | One filter. The rota, the calendar, the WFH service and the dashboard all read the same set, so they cannot disagree. |
| Invalid entries | Logged and skipped | A typo must not stop the app from booting. |
| Changing the list | Needs a container restart | Accepted. A config file would avoid the restart; that is the step up if it becomes painful, and it does not touch the filter. |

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

- `Store` gains a `working WorkingDates` field, and `NewStore(working WorkingDates)`
  takes it. `NewService` builds the set from the environment and passes it down.
- `rebuildLocked()` — the single place where the feeds are merged into the holiday set —
  skips any date the working set contains. The merged set therefore never holds a date
  the operator has declared a working day.

`internal/holiday/service.go`:

- `NewService` reads the list once, at construction, and logs it:
  `holiday working dates: 12-24, 12-31 (2 entries)`. An empty list logs nothing and
  changes nothing.

Nothing else changes. `Service.IsHoliday`, `Service.ShouldSkipDate`,
`Service.GetSkipReason`, `db.IsHoliday` (the checker the WFH service calls) and the
calendar's `HolidayLookup` all read the store's merged set, so a listed date:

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

## Tests

- `internal/holiday/working_dates_test.go` — parsing (`MM-DD`, `YYYY-MM-DD`, mixed,
  surrounding whitespace, empty string); invalid entries are skipped and do not fail the
  parse; `Contains` for both forms; an `MM-DD` entry matches the same day in a different
  year; an exact entry does not match other years.
- `internal/holiday/store_test.go` — a feed that lists a working date: the merged set
  does not hold it, the other holidays from the same feed survive, and `GetCount`
  reflects the drop.
- `internal/rota/engine_test.go` — integration: a duty row is created for a date the
  feed calls a holiday when the date is on the working list.
- `internal/calendar/ical_test.go` — no "Office Closed" event for a working date; the
  event is still emitted for a date that is not on the list.

## Documentation

- `README.md` — the configuration table gains `HOLIDAY_WORKING_DATES` (default and
  meaning).
- `internal/web/templates/help.html` — the configuration table gains the same row. The
  help page is operator-facing, so it describes what the variable does, not the
  implementation.

## Risks

- The list is global: every feed's holiday on a listed date is dropped, including one
  the workplace really does observe. That is the intent — the operator is declaring the
  date a working day — but it is a blunt instrument. There are no per-feed exceptions.
- A month-day entry also matches a year in which that date is not a holiday at all. The
  filter is then a no-op, which is harmless.
- Changing the list needs a container restart. If that becomes a problem, the same
  `WorkingDates` type can be filled from a file instead of the environment; the parse,
  the filter and every consumer stay as they are.
