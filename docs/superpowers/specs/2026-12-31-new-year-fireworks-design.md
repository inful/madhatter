# New Year's Eve fireworks on the dashboard

**Date:** 2026-12-31
**Status:** draft — waiting for review
**Issue:** (created alongside this document)

## Intent

It is New Year's Eve, and MadHatter should celebrate: on 31 December the dashboard
fires a short fireworks show. The rota app already has a house pattern for celebratory
effects — falling snow in December, autumn leaves, the full-team confetti, the birthday
blast — so this is one more of those, not a new idea.

## Goals

- The dashboard fires a fireworks show on 31 December (the app's UTC day).
- Nothing fires on any other day.
- An operator can switch it off with one environment variable, like every other effect.
- The OS-level "reduce motion" preference silences it, like the snow and the leaves.
- No new dependency, no new asset, no CSS, no banner, no app-wide theme.

## Non-goals

- A countdown window (30 December – 1 January). The operator chose the 31st alone.
- The Christmas *theme*'s shape (a body class, a re-skin and a banner on every page).
  That is the other house pattern; the fireworks are an *effect*, and effects live on the
  dashboard.
- "Happy New Year" copy or a banner.
- Configurable dates, or a year-by-year schedule.

## Decisions

| Decision | Choice | Why |
|---|---|---|
| Window | 31 December only | The operator's choice, twice asked: the night itself. |
| Where | The dashboard, like snow, leaves, confetti and the birthday blast | The house has two seasonal patterns: a *theme* that reaches every page (Christmas) and an *effect* on the dashboard. A fireworks show is an effect. |
| Mechanism | The vendored `canvas-confetti` bundle, fired in the fireworks style | No new dependency and no new asset: the library is already vendored, and the existing full-team burst is adapted from the same upstream fireworks demo. |
| The operator switch | `FIREWORKS_ENABLED`, default on | The house rule: one switch per effect (`SNOW_ENABLED`, `LEAVES_ENABLED`, `CONFETTI_ENABLED`, `BIRTHDAY_CONFETTI_ENABLED`). |
| Where the flag is computed | In `loadDashboardData`, next to the other four flags | The fireworks gate reads no day context — no team, no business day, no birthday. It is the operator gate AND the date, and nothing else. `funEffectsFor` keeps its four gates and its signature; a fifth parameter would buy nothing. |
| The show | A burst every 400 ms for 8 seconds, each from a random point in the upper half of the viewport | A show, not one bang. The interval and the length are named constants so a test can pin them from the JS source, the way the birthday burst's schedule is pinned today. |
| Reduced motion | Respected at the call site | The house rule: `canvas-confetti`'s own option only covers single bursts, so the snow and the leaves check the OS preference by hand. |
| The colours | Gold, red, green, blue and white | New Year's Eve, not the pink-and-gold birthday palette — the two must not look alike. |

## Design

**`internal/web/new_year.go`** (new, beside `christmas.go`) — the window:

```go
// The fireworks window: New Year's Eve.
const newYearEveDay = 31

// isNewYearsEve reports whether t falls on New Year's Eve.
func isNewYearsEve(t time.Time) bool {
    return t.Month() == time.December && t.Day() == newYearEveDay
}
```

**`internal/web/handler.go`** — one field and one env read, beside the other effect gates:

```go
fireworksEnabled bool     // FIREWORKS_ENABLED, default true
```

**`internal/web/dashboard_data.go`** — the flag, next to the other four:

```go
// The New Year's Eve fireworks are a pure calendar window: the
// operator gate and the date, nothing else. They are computed apart
// from funEffectsFor because the other four gates all read the day's
// context — the team, the business day, the birthday — and this one
// reads none.
fireworks := h.fireworksEnabled && isNewYearsEve(now)
data["FunEffectsFireworks"] = fireworks
```

The doc comment on `funEffectsFor` gains a line naming the fifth flag, so the list of
gates stays honest.

**`internal/web/templates/dashboard.html`** — one attribute on the config div, beside
the other four:

```html
data-fireworks="{{if .FunEffectsFireworks}}true{{else}}false{{end}}"
```

**`internal/web/assets/js/fun-effects.js`** — read the flag, fire the show:

- `init()` reads `data-fireworks` and, when the OS asks for reduced motion, does not
  fire it.
- `fireNewYearFireworks()` fires a burst every `FIREWORK_INTERVAL_MS` (400 ms) until
  `FIREWORK_SHOW_MS` (8 s) have passed. Each burst is 40 particles from a random
  `x` and a `y` in the upper half of the viewport, with the five festive colours.
- The "canvas-confetti global not available" guard covers the new flag too, so an
  offline deploy logs a warning instead of throwing.

## Tests

- `internal/web/new_year_test.go` — the window: 31 December is in; 30 December, 1
  January and every other month are out.
- The flag and the switch — the dashboard data: on 31 December the flag is true; on
  30 December it is false; with `FIREWORKS_ENABLED=false` it is false on 31 December
  too.
- The template — the config div carries `data-fireworks="true"` on 31 December and
  `"false"` otherwise.
- The JS source — the show's constants are present (the interval and the length), the
  reduced-motion guard covers the new flag, and the new flag is in the "library not
  available" warning. The house already reads the vendored JS source from a Go test
  (`fun_effects_birthday_test.go`); this follows that pattern.

## Documentation

- `README.md` — the features bullet that lists the seasonal effects gains the
  fireworks; the env-var table gains a `FIREWORKS_ENABLED` row.
- `internal/web/templates/help.html` — the paragraph about the seasonal effects gains a
  sentence: on New Year's Eve the dashboard fires fireworks.

## Risks

- The show fires once per dashboard load on the 31st. An operator who finds it
  distracting sets `FIREWORKS_ENABLED=false` — the same escape hatch every other effect
  has.
- The app's day is the UTC day, so the show is off from 00:00 UTC on 1 January. In a
  deployment east of UTC (Europe/Oslo) that is 02:00 local on New Year's Day, so the
  whole of New Year's *Eve* local time is covered — the night people mean. A deployment
  **west** of UTC sees it the other way round: the UTC day 31 December runs from 19:00
  local on the 31st to 19:00 local on the 1st, so a user opening the dashboard in the
  evening of New Year's Eve sees nothing and one opening it in the morning of the 1st
  does. That is the app's UTC-day rule working as designed, not a bug in the window —
  but the show does not follow the local night everywhere.
- The effect reaches the dashboard only. Someone who wants the whole app to sparkle on
  New Year's Eve would want the Christmas theme's shape instead — that is a separate
  request, and it is not what this builds.
