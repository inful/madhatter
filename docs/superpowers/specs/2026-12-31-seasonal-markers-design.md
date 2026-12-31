# The year's four turning points: both equinoxes and both solstices

**Date:** 2026-12-31
**Status:** draft — waiting for review
**Issue:** (created alongside this document)

## Intent

MadHatter marks one turning point of the year today — the autumnal equinox, with falling
leaves on 23 September. The operator wants the whole set: the vernal equinox, the summer
solstice, the autumnal equinox and the winter solstice. Each gets its own effect on its
own day.

## Goals

- A marked effect on the vernal equinox (March), the summer solstice (June), the
  autumnal equinox (September, which exists) and the winter solstice (December).
- Each effect is switchable off on its own, the way every other effect is.
- The OS-level "reduce motion" preference silences them.
- No new dependency, no new asset.

## Non-goals

- A computed equinox or solstice. The house already uses fixed days — `autumnalEquinoxDay`
  is 23 September, and the real equinox drifts by a day around that. The new markers
  follow the same simplification.
- A theme, a banner or a colour change for any of them. These are effects, like the
  leaves and the snow.
- Changing the autumnal equinox's existing behaviour. Its gate — the whole team on-site
  on a business day — stays as it is.

## Decisions

| Decision | Choice | Why |
|---|---|---|
| The set | Vernal equinox 20 March, summer solstice 21 June, autumnal equinox 23 September, winter solstice 21 December | The operator's answer: both solstices and both equinoxes. The four days are the middle of the real windows, the way 23 September is the middle of the autumnal window. |
| One shared gate | A `seasonalMarkerFor(now, month, day, enabled)` helper: the operator switch and the calendar window, nothing else | The house's one-bespoke-gate-per-effect pattern was already at its limit — `funEffectsFor` had eight parameters and the New Year's Eve fireworks had to be computed apart from it. Three more gates would have made it worse. The helper is the same shape as the fireworks' own gate, so the fireworks join it too. |
| The autumnal equinox keeps its own gate | It still needs the whole team on-site on a business day | It is an existing feature and its behaviour must not change. It is the odd one out: it celebrates the team being in, while the other three mark the year. |
| The other three are calendar-only | They fire on the date, whoever is in | A solstice is a marker of the year, not a team celebration. It also matters in practice: 20 March, 21 June and 21 December each fall on a weekend about one year in three, and the equinox's team gate would silently do nothing in those years. |
| The effects | Vernal: rising green (🌷 🌱 🌿). Summer: rising sun (☀️ 🌞). Winter: falling snowflakes (❄️ ⛄) | The rising motion is the opposite of the leaves and the snow — the year turning up. The autumnal equinox keeps its falling leaves. |
| One JS helper for the three | A single `stormEmojiParticles` helper takes the shapes, the colours, the gravity and the drift; the three recipes are three calls | The three are near-copies of each other. The autumnal equinox's own recipe keeps its code — it is a working feature and nothing pins its parameters, so merging it would be an unmeasured change. |
| The emoji | Baked with `safeShapeFromText`, the helper that drops a shape whose emoji font is missing | The helper already exists for the birthday blast. The autumnal recipe calls `shapeFromText` directly, and a missing font would take the whole page down; the new recipes do not. |
| The switches | `VERNAL_EQUINOX_ENABLED`, `SUMMER_SOLSTICE_ENABLED`, `WINTER_SOLSTICE_ENABLED`, default on | The house rule: one switch per effect. `LEAVES_ENABLED` stays as it is. |
| Reduced motion | The call site skips the marker, and the storm helper carries the library's own `disableForReducedMotion` | The house rule, and the fireworks' recipe already carries the library's switch. |

## Design

**`internal/web/seasonal.go`** (new) — the year's turning points in one place:

```go
// The days the app treats as the year's turning points: the two
// equinoxes and the two solstices. Fixed days, the way the autumnal
// equinox already was — the real dates drift by a day around these.
const (
	vernalEquinoxDay   = 20
	summerSolsticeDay  = 21
	autumnalEquinoxDay = 23
	winterSolsticeDay  = 21
)

// seasonalMarkerFor reports whether the marker on the given month and
// day fires: the operator switch and the calendar window, and
// nothing else.
func seasonalMarkerFor(now time.Time, month time.Month, day int, enabled bool) bool {
	return enabled && now.Month() == month && now.Day() == day
}
```

`internal/web/new_year.go` keeps the New Year's Eve day constant and loses its own gate —
the fireworks call `seasonalMarkerFor(now, time.December, newYearEveDay, enabled)`.

**`internal/web/handler.go`** — three switches beside the existing ones, read once at
construction.

**`internal/web/dashboard_data.go`** — three flags in the data map, computed apart from
`funEffectsFor` (they read no day context), plus the autumnal equinox's constant moving
here from this file.

**`internal/web/templates/dashboard.html`** — three attributes on the config div:
`data-vernal-equinox`, `data-summer-solstice`, `data-winter-solstice`.

**`internal/web/assets/js/fun-effects.js`** — three flags read in `init()`, three calls
beside the existing ones, one `stormEmojiParticles` helper the three recipes share:

```js
    // stormEmojiParticles fires a storm of emoji particles: one per
    // animation frame, a random shape from the set, and a gravity
    // that decides whether they fall or rise.
    function stormEmojiParticles(shapes, colors, opts) { ... }
```

The three recipes: the vernal equinox rises (negative gravity, greens and a blossom
pink), the summer solstice rises (negative gravity, gold and amber), the winter solstice
falls (positive gravity, pale blue and silver).

## Tests

- `internal/web/seasonal_test.go` — the window: each marker fires on its day and on no
  other day; the operator switch silences it.
- The three flags in the dashboard data — the same integration shape as the fireworks'
  (the clock pinned, the data flow driven).
- The template — the three attributes are on the div, true and false.
- The JS source — the three flags are read, the reduced-motion guard covers them, the
  "library not available" warning names them, and the shared helper exists with its
  three call sites.

## Documentation

- `README.md` — the fun-effects bullet gains the three markers; the env-var table gains
  three rows.
- `internal/web/templates/help.html` — the seasonal paragraph gains the three markers.

## Risks

- **The equinoxes and solstices are fixed days, and the real ones drift.** The app
  already made that trade for the autumnal equinox; the same drift now applies to three
  more days.
- **The autumnal equinox's gate stays stricter than its siblings.** On a weekend, or a
  day the team is not all in, the leaves still do not fire while the other three do.
  That is deliberate — it is the existing behaviour — but it is an asymmetry a reader
  of the code will notice.
- **The winter solstice lands inside the Christmas theme** (18–24 December) and inside
  the December snow. Three December effects on one night: the theme's CSS snow, the
  solstice's emoji flurry, and the New Year's Eve fireworks two days later.
- **The rising storms need negative gravity**, which the vendored library supports, but
  which no other recipe in the app uses yet.
