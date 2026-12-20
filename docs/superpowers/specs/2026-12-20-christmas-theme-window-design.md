# The festive window starts seven days before Christmas and ends on the 24th

**Date:** 2026-12-20
**Status:** draft — waiting for review
**Issue:** (created alongside this document)

## Intent

The Christmas theme currently runs from 1 December through 25 December. The operator
wants it to start seven days before Christmas — 18 December — and its last active day
to be 24 December. The theme is a decoration; the change is to when it is on.

## Goals

- The theme is on from 18 December through 24 December, inclusive.
- Nothing else about the theme changes: the same body class, the same banner, the same
  CSS-only snow, the same `CHRISTMAS_THEME_ENABLED` kill switch.

## Non-goals

- Moving the theme to other months, or making the window configurable. The window is
  calendar-driven, and it stays that way.
- Changing the theme's appearance.

## Decisions

| Decision | Choice | Why |
|---|---|---|
| First day | 18 December | Seven days before Christmas Day (25 December). |
| Last day | 24 December | The operator's instruction: the last active day is the 24th. Christmas Day itself is no longer decorated. |
| Configurable window | No | The window stays a pair of constants. A configurable window is a feature nobody asked for. |
| The dashboard snow | Unchanged | `SNOW_ENABLED` is a separate feature with its own operator gate, and it paints through the whole of December. After this change, 1–17 and 25–31 December have falling snow but the standard skin and no banner. Narrowing the snow window would be a second, unrequested change; it is left alone deliberately. |
| The UTC/local split at the boundary | Unchanged | The page-date path is UTC (`currentDayForTemplate`) while the server-clock fallback in `xmasThemeForTemplate` is local. The split is pre-existing and the window move does not make it worse. |

## Design

`internal/web/christmas.go` — the two constants and the comments that describe them:

```go
// The festive window. The Christmas theme runs from 18 December
// through 24 December, inclusive.
const (
    christmasThemeFirstDay = 18
    christmasThemeLastDay  = 24
)
```

`isChristmasSeason` is unchanged: it already compares the day against the two
constants, so the new bounds take effect as soon as the constants change.

The `CHRISTMAS_THEME_ENABLED` gate is untouched — it still switches the theme off for
the whole window, and it still defaults to on.

## Tests

`internal/web/christmas_test.go` — the table that pins the window moves with it:

- `FirstDay` — 18 December is inside the window.
- `DayBeforeWindow` — 17 December is outside.
- `MidWindow` — 20 December is inside.
- `LastDay` — 24 December at 23:59 is inside (the case that was `ChristmasDay`; it keeps
  the "last instant" pin).
- `DayAfterWindow` — 25 December at 00:00 is **outside** (this is the behaviour that
  changes: Christmas Day itself is no longer decorated).
- `January` — outside.

The two rendering tests (`TestChristmasTheme_RendersInsideSeason` and
`TestChristmasTheme_AbsentOutsideSeason`) render the base template on fixed dates, so
their dates move inside the new window: the "inside" case renders 18 December, and the
"outside" case renders 17 December, 25 December and 1 January.

`TestChristmasTheme_UnparseableDateFallsBackToServerClock` pins the server clock to a
date inside the window; that pin moves to 18 December.

`TestChristmasTheme_SantaHatRulePresent` renders a day inside the window; that date
moves to 18 December. (Its assertions do not actually depend on the theme being on —
they grep the stylesheet — so the date is cosmetic.)

**The kill-switch test needs a fix, not just a new date.**
`TestChristmasTheme_EnvGateDisablesTheme` currently renders 2026-12-15, which is
*outside* the new window. Left alone it would still pass — but vacuously: the window
alone excludes 15 December, so the test would pass even if `CHRISTMAS_THEME_ENABLED`
were ignored entirely. The test must render a date **inside** the window (20 December),
and it must gain a positive control — with the gate on, the same date renders the
theme — so it cannot pass by accident.

### The prose in the code

The window is stated in four more places, and they move with it:

- `internal/web/templates.go:103` — "the calendar window (1-25 December inclusive)";
- `internal/web/templates/base.html:73` — "the seasonal gate is open (1-25 December, …)";
- `internal/web/assets/css/base.css` — two copies of the same comment block ("Christmas
  theme (1-25 December)"), one of which is a near-duplicate of the other (they differ
  only in the file they name). **The duplicate is deleted**, not updated twice.
- `internal/web/christmas_test.go` — the comment above the table ("the theme must be on
  for Christmas Day itself and off again on the 26th") and the comment in the
  fallback test ("this test only passes between 1 and 25 December").

## Documentation

- `README.md` — the feature bullet and the `CHRISTMAS_THEME_ENABLED` row both state the
  window ("From 1 to 25 December", "between **1 and 25 December inclusive**"). Both
  become 18 to 24 December, and the "switches itself off on the 26th" wording becomes
  "switches itself off on the 25th".
- `internal/web/templates/help.html` — the holiday paragraph states the window
  ("Between 1 and 25 December … It switches itself off again on 26 December"). Both
  dates move.

## Risks

- The 25th is no longer decorated. That is the operator's instruction, and it is worth
  a second confirmation before the change ships, because it is the one behavioural
  difference a user would notice.
- The `docs/INTERFACE_REVIEW.md` mention of the theme describes a colour contrast
  problem on the dashboard header, not the window. It needs no change.
