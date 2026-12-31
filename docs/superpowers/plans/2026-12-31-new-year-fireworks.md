# New Year's Eve Fireworks Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The dashboard fires a fireworks show on 31 December, switchable off by an operator, silent when the OS asks for reduced motion.

**Architecture:** One more of the dashboard's celebratory effects, in the house pattern: a Go-side calendar window and operator gate resolve a boolean, the dashboard template renders it as a `data-*` attribute on the hidden `#fun-effects-config` div, and the vendored `fun-effects.js` reads it and fires the already-vendored `canvas-confetti` bundle in the fireworks style. No new dependency, no new asset, no CSS, no banner.

**Tech Stack:** Go 1.26, html/template, HTMX pages, the vendored `canvas-confetti` bundle (`internal/web/assets/js/canvas-confetti.browser.min.js`), plain JS in `internal/web/assets/js/fun-effects.js`.

**Spec:** `docs/superpowers/specs/2026-12-31-new-year-fireworks-design.md` — the plan argues from the spec, so the spec travels with it; executors read both.

## Global Constraints

- The window is **31 December only**. The operator chose the night itself, twice asked. No countdown window, no configurable dates.
- The effect lives on the **dashboard only** — the house pattern for *effects*. The Christmas *theme* (body class, re-skin, banner on every page) is a different pattern and is not touched.
- **No new dependency, no new asset.** The fireworks are the vendored `canvas-confetti` bundle.
- Every other effect has an operator switch that defaults to on; this one is `FIREWORKS_ENABLED`, default `true`.
- The OS-level `prefers-reduced-motion: reduce` preference silences the show, like the snow and the leaves.
- The app's day is the **UTC** day (`time.Now().UTC()`), so the show is off from 00:00 UTC on 1 January.
- The page's CSP is `script-src 'self'`: the JS lives in `internal/web/assets/js/` and is loaded by a `<script src>` tag — never an inline `<script>` block.
- Comments end with a period (`godot`); the linter allows zero issues (`golangci-lint run`).

## Review Focus

- **A day other than 31 December** — the show must be silent on 30 December, on 1 January and in every other month, whatever the team is doing.
- **`FIREWORKS_ENABLED=false`** — the show must be silent on 31 December too; the switch is the operator's only escape hatch.
- **The OS reduced-motion preference** — the show must not run at all, not "run quieter".
- **The vendored bundle failing to load** (offline deploy) — the dashboard must still render, with the house's warning in the console, not an exception.
- **A second dashboard load on the same night** — the show fires once per page load, like every other effect; it must not stack into an unreadable mess on a tab that is refreshed often.

---

### Task 1: The window and the gate

**Files:**
- Create: `internal/web/new_year.go`
- Test: `internal/web/new_year_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces: `isNewYearsEve(now time.Time) bool` and `fireworksFor(now time.Time, enabled bool) bool` in package `web`.

- [ ] **Step 1: Write the failing test**

`internal/web/new_year_test.go`, package `web`:

- `TestFireworksFor_TheWindowIsNewYearsEve` — a table over `fireworksFor(day, true)`: 31 December at 20:00 → true; 31 December at 23:59 → true; 30 December → false; 1 January → false; 15 December → false; 31 July → false.
- `TestFireworksFor_TheOperatorSwitch` — `fireworksFor(31 December, false)` → false.

Use `github.com/stretchr/testify/assert` (the house's assertion library in this package).

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test ./internal/web/ -run TestFireworksFor -v`
Expected: FAIL — `undefined: fireworksFor`.

- [ ] **Step 3: Implement the window and the gate in `internal/web/new_year.go`**

- The constant `newYearEveDay = 31`, with a comment saying the window is the night itself, by the operator's choice.
- `isNewYearsEve(now time.Time) bool` — `now.Month() == time.December && now.Day() == newYearEveDay`.
- `fireworksFor(now time.Time, enabled bool) bool` — `enabled && isNewYearsEve(now)`, with a comment saying it is computed apart from `funEffectsFor` because the other gates read the day's context (the team, the business day, the birthday) and this one reads none.

The file's package clause and import (`time`) only.

- [ ] **Step 4: Run the test to verify it passes**

Run: `go test ./internal/web/ -run TestFireworksFor -v`
Expected: PASS — both tests.

- [ ] **Step 5: Commit**

```bash
git add internal/web/new_year.go internal/web/new_year_test.go
git commit -m "feat(web): the New Year's Eve fireworks window

The show fires on 31 December and nowhere else, and the operator
switch silences it."
```

---

### Task 2: The operator switch

**Files:**
- Modify: `internal/web/handler.go` — the fun-effects toggles block (the fields, around line 85) and the construction block (the env reads, around line 362).
- Test: `internal/web/handler_fun_effects_test.go`

**Interfaces:**
- Consumes: nothing from Task 1 (the switch is read here; the gate is applied in Task 3).
- Produces: `Handler.fireworksEnabled bool`, read once at construction from `FIREWORKS_ENABLED` (default `true`).

- [ ] **Step 1: Write the failing test**

In `internal/web/handler_fun_effects_test.go`, beside the existing `CONFETTI_ENABLED` cases — reuse whatever handler-construction helper that file's existing cases use:

- `TestFireworksEnabled_DefaultsToOn` — with `FIREWORKS_ENABLED` unset, `h.fireworksEnabled` is true.
- `TestFireworksEnabled_EnvDisabled` — with `FIREWORKS_ENABLED=false`, `h.fireworksEnabled` is false.

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test ./internal/web/ -run TestFireworksEnabled -v`
Expected: FAIL — `h.fireworksEnabled undefined`.

- [ ] **Step 3: Implement the switch in `internal/web/handler.go`**

- Add the field `fireworksEnabled bool` to the fun-effects toggles block, after `birthdayConfettiEnabled`.
- Add `fireworksEnabled: envutil.Bool("FIREWORKS_ENABLED", true),` to the construction block, after the `birthdayConfettiEnabled` line.
- Extend the toggles block's doc comment to name `FIREWORKS_ENABLED` in its list of env vars, and say the dashboard template renders the flag into the `FunEffectsFireworks` data-map value.

- [ ] **Step 4: Run the test to verify it passes**

Run: `go test ./internal/web/ -run TestFireworksEnabled -v`
Expected: PASS — both tests.

- [ ] **Step 5: Commit**

```bash
git add internal/web/handler.go internal/web/handler_fun_effects_test.go
git commit -m "feat(web): the FIREWORKS_ENABLED operator switch"
```

---

### Task 3: The flag and the template attribute

**Files:**
- Modify: `internal/web/dashboard_data.go` — the fun-effects block (around line 600) and the doc comment on `funEffectsFor` (around line 516).
- Modify: `internal/web/templates/dashboard.html` — the `#fun-effects-config` div (around line 64) and the comment above it (around line 48).
- Test: `internal/web/dashboard_fun_effects_template_test.go`

**Interfaces:**
- Consumes: `fireworksFor(now, enabled)` from Task 1, `Handler.fireworksEnabled` from Task 2.
- Produces: the data-map key `FunEffectsFireworks` (bool) and the template attribute `data-fireworks` on `#fun-effects-config`.

- [ ] **Step 1: Write the failing test**

`internal/web/dashboard_fun_effects_template_test.go` has a helper,
`renderDashboardForFunEffects(t, confetti, snow, leaves, birthday)`, that renders the
dashboard template with a minimal data map. Give it a fifth flag:

- add a `funEffectsFireworks bool` parameter,
- put `"FunEffectsFireworks": funEffectsFireworks` in the data map,
- pass `false` at the eight existing call sites.

Then add:

- `TestDashboard_FunEffects_FireworksOnNewYearsEve` — the body contains `data-fireworks="true"`.
- `TestDashboard_FunEffects_FireworksOff` — the body contains `data-fireworks="false"`.

The date itself is not this test's business: the template renders whatever the data map
says, and the date lives in the pure gate of Task 1.

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test ./internal/web/ -run "Fireworks" -v`
Expected: FAIL — the attribute is not in the rendered page.

- [ ] **Step 3: Implement the flag**

In `internal/web/dashboard_data.go`, beside the other four flags:

```go
	// The New Year's Eve fireworks are a pure calendar window: the
	// operator gate and the date, and nothing else. They are
	// computed apart from funEffectsFor because the other four gates
	// read the day's context — the team, the business day, the
	// birthday — and this one reads none.
	data["FunEffectsFireworks"] = fireworksFor(now, h.fireworksEnabled)
```

`now` in that function is the dashboard's UTC today (`time.Now().UTC()`).

Extend the `funEffectsFor` doc comment with one line naming the fifth flag and saying
it is computed apart, and why — so the list of gates stays honest.

- [ ] **Step 4: Implement the template attribute**

In `internal/web/templates/dashboard.html`, inside the `#fun-effects-config` div, after
the `data-birthday-confetti` attribute:

```html
     data-fireworks="{{if .FunEffectsFireworks}}true{{else}}false{{end}}"
```

Extend the comment above the div to name the flag and the effect.

- [ ] **Step 5: Run the test to verify it passes**

Run: `go test ./internal/web/ -run "Fireworks" -v`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add internal/web/dashboard_data.go internal/web/templates/dashboard.html internal/web/dashboard_fun_effects_template_test.go
git commit -m "feat(web): the dashboard turns the fireworks on for New Year's Eve"
```

---

### Task 4: The show

**Files:**
- Modify: `internal/web/assets/js/fun-effects.js` — `init()` (the flag read, the call site, the missing-library warning) and a new `fireNewYearFireworks()`.
- Test: `internal/web/fun_effects_fireworks_test.go` (new).

**Interfaces:**
- Consumes: the `data-fireworks` attribute from Task 3.
- Produces: `fireNewYearFireworks()` in the vendored JS; the constants `FIREWORK_INTERVAL_MS` (400) and `FIREWORK_SHOW_MS` (8000).

- [ ] **Step 1: Write the failing test**

`internal/web/fun_effects_fireworks_test.go`, package `web`. The reader helper
`readFunEffectsJS` and the embedded asset live in `internal/web/fun_effects_birthday_test.go` —
the new file is in the same package, so it calls that helper directly.

One test, `TestFireworksJS_TheShowIsConfigured`, asserting on the source:

- it contains `FIREWORK_INTERVAL_MS = 400` and `FIREWORK_SHOW_MS = 8000`,
- it contains `function fireNewYearFireworks(`,
- it contains `wantFireworks && !prefersReducedMotion()` — the OS reduced-motion
  preference must silence the show,
- it contains `wantConfetti || wantSnow || wantLeaves || wantBirthday || wantFireworks` —
  the missing-library warning must name the new flag,
- `strings.Count(src, "fireNewYearFireworks()")` is 1 — the show is fired from one
  place, once per page load.

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test ./internal/web/ -run TestFireworksJS -v`
Expected: FAIL — the constants and the function are not in the JS.

- [ ] **Step 3: Implement the show in `internal/web/assets/js/fun-effects.js`**

In `init()`:

- read the flag beside the other four:
  `var wantFireworks = cfg.getAttribute('data-fireworks') === 'true';`
- fire it beside the others, guarded by the OS preference:
  `if (wantFireworks && !prefersReducedMotion()) { fireNewYearFireworks(); }`
- add `|| wantFireworks` to the "canvas-confetti global not available" warning condition.

The show itself, placed after `fireFullTeamBurst`:

```js
    // The New Year's Eve fireworks: a burst every FIREWORK_INTERVAL_MS
    // for FIREWORK_SHOW_MS, each from a random point in the upper half
    // of the viewport. The colours are New Year's Eve — gold, red,
    // green, blue, white — and not the birthday's pink and gold, so a
    // user watching both can tell them apart.
    var FIREWORK_INTERVAL_MS = 400;
    var FIREWORK_SHOW_MS = 8000;

    function fireNewYearFireworks() {
        var animationEnd = Date.now() + FIREWORK_SHOW_MS;
        var colors = ['#ffd166', '#ef476f', '#06d6a0', '#118ab2', '#ffffff'];

        function burst() {
            window.confetti({
                particleCount: 40,
                startVelocity: 30,
                spread: 360,
                ticks: 60,
                scalar: 0.8,
                colors: colors,
                origin: { x: Math.random(), y: Math.random() * 0.5 }
            });
        }

        (function frame() {
            burst();
            if (Date.now() < animationEnd) {
                setTimeout(frame, FIREWORK_INTERVAL_MS);
            }
        }());
    }
```

- [ ] **Step 4: Run the test to verify it passes**

Run: `go test ./internal/web/ -run TestFireworksJS -v`
Expected: PASS.

- [ ] **Step 5: Run the whole package**

Run: `go test ./internal/web/`
Expected: PASS — no other test broke.

- [ ] **Step 6: Commit**

```bash
git add internal/web/assets/js/fun-effects.js internal/web/fun_effects_fireworks_test.go
git commit -m "feat(web): the New Year's Eve fireworks show"
```

---

### Task 5: The documentation

**Files:**
- Modify: `README.md` — the fun-effects feature bullet (line 19) and the env-var table (after the `BIRTHDAY_CONFETTI_ENABLED` row, line 237).
- Modify: `internal/web/templates/help.html` — the "Seasonal touches" paragraph (line 167).

**Interfaces:**
- Consumes: nothing (prose only).
- Produces: nothing.

- [ ] **Step 1: Update the README feature bullet**

The bullet at line 19 lists the dashboard's effects and their gates. Add the fireworks to
it, naming the new gate: the effects become "Confetti burst when the full team is
on-site, December snow, autumnal-equinox falling leaves, New Year's Eve fireworks on 31
December", and the gates become `CONFETTI_ENABLED`, `SNOW_ENABLED`, `LEAVES_ENABLED`,
`FIREWORKS_ENABLED`.

- [ ] **Step 2: Add the env-var row**

In the env-var table, after the `BIRTHDAY_CONFETTI_ENABLED` row:

```
| `FIREWORKS_ENABLED` | `true` | Enables a fireworks show on the dashboard on New Year's Eve (31 December): a burst every 400 ms for 8 seconds, in gold, red, green, blue and white. Uses the vendored canvas-confetti library; the show short-circuits entirely when `prefers-reduced-motion: reduce` is set. |
```

- [ ] **Step 3: Update the help page**

In the "Seasonal touches" section (the paragraph at line 167), add a sentence:

> On New Year's Eve the dashboard fires a fireworks show — a burst every few seconds for eight seconds, in gold, red, green, blue and white. It is gone by the time the new year starts, and an operator can switch it off with `FIREWORKS_ENABLED=false`.

- [ ] **Step 4: Verify the docs match the code**

Run: `grep -n "FIREWORKS_ENABLED" README.md internal/web/templates/help.html`
Expected: the README row and the help sentence are both there.

- [ ] **Step 5: Commit**

```bash
git add README.md internal/web/templates/help.html
git commit -m "docs: the New Year's Eve fireworks"
```

---

### Task 6: The gate and the release

**Files:** none — verification and release only.

**Interfaces:**
- Consumes: everything above.
- Produces: the published release.

- [ ] **Step 1: Run the whole gate locally**

Run: `go build ./... && go test ./... && golangci-lint run && gofumpt -l .`
Expected: build ok, no test failures, `0 issues.` from the linter, no files listed by gofumpt.

- [ ] **Step 2: Run the browser suite**

Run: `go test -tags=e2e -count=1 ./internal/e2e/...`
Expected: `ok`.

- [ ] **Step 3: Push the branch and open the pull request**

`main` is protected, so the change goes through a PR:

```bash
git checkout -b feat/new-year-fireworks
git push -u origin feat/new-year-fireworks
gh pr create --base main --head feat/new-year-fireworks \
  --title "feat: New Year's Eve fireworks on the dashboard" \
  --body "<the design summary>"
```

- [ ] **Step 4: Wait for CI, then merge**

Run: `gh pr checks <number>` until nothing is pending. All five checks (lint, test, e2e,
deadcode, build) must pass.

Then: `gh pr merge <number> --squash --delete-branch`.

- [ ] **Step 5: Cut the release**

The last release was `v0.57.1`; this is a feature, so the next tag is `v0.58.0`.

```bash
git checkout main && git reset --hard origin/main
git tag -a v0.58.0 -m "v0.58.0 — New Year's Eve fireworks

- feat: the dashboard fires a fireworks show on New Year's Eve
- feat: FIREWORKS_ENABLED switches the show off
"
git push origin v0.58.0
```

- [ ] **Step 6: Watch the release workflow**

Run: `gh run list --workflow release.yml --limit 1` until the run completes, then
`gh release view v0.58.0` to confirm the assets and the container image are published.
