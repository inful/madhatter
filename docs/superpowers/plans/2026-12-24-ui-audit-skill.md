# The UI audit skill — implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A `ui-audit` skill in the repository that audits the app's interface the way `ponytail-audit` audits its code — a repeatable sweep of every page at three viewports, measurements from a probe script, and a ranked plain-English report that changes nothing.

**Architecture:** Three pieces. `cmd/seed` writes a fixture into a temporary database so the pages have something on them. `.claude/skills/ui-audit/scripts/probe.js` measures one rendered page and returns only what failed. `SKILL.md` tells an agent how to stand the app up, sweep it, look at the screenshots, and write the report. The skill drives the chrome-devtools MCP, whose `evaluate_script` takes the probe by path and writes its JSON to a file, so the numbers never pass through the conversation.

**Tech Stack:** Go 1.25 (the seeder, against `internal/database` and `internal/rota`), plain JavaScript (the probe), chromedp (the e2e test that proves the probe works), Markdown (the skill).

**Spec:** `docs/superpowers/specs/2026-12-24-ui-audit-skill-design.md`

## Global Constraints

- The skill changes no code and writes nothing into `docs/`. Its output is the conversation.
- The probe is a **screen, not a verdict**. A contrast failure is only a finding after it has been confirmed in the screenshot. A number the screenshot shows to be legible is dropped.
- The audit logs in **exactly once**. The auth callback's rate limiter is 10 tokens, 10 a minute, per IP (`internal/web/handler.go:34`); the suite already spends seventeen. No test and no step in this plan may spend a second token per test.
- The app's real database is never touched. Everything runs against a temporary directory.
- Contrast thresholds: **4.5:1** for normal text, **3:1** for large text (24px, or 18.66px bold). Type-size floor: **12px**. Measure ceiling: **90 characters a line**. Target size floor: **24×24**.
- The sweep runs as the seeded administrator, who is `dev@example.com` and the first user to log in — so the first user to log in becomes the admin (`internal/auth/development_store.go`).
- The festive theme is out of scope: the sweep sets `CHRISTMAS_THEME_ENABLED=false`.
- The sweep sets `WFH_PURGE_ENABLED=false` (the purge would delete seeded history) and `WFH_SETTLEMENT_INTERVAL=24h` (the settlement scheduler would otherwise materialise rows mid-sweep).

## Review Focus

Five input classes or failure modes the spec implies that no task's tests exercise, most likely to bite first:

1. **A page the skill lists that the app does not serve** — a route renamed or removed leaves the skill pointing at a 404, and the audit silently loses a page. Task 3 pins this.
2. **A text element whose background is a gradient** — the probe can only report one ratio for the whole gradient, so a short label at its light end reads as a failure. The probe must not be trusted here; the skill says so, and Task 2's probe must not claim otherwise.
3. **The fixture landing on a weekend or a holiday** — the rota would be empty and the matrix blank, so the audit would look at empty pages and find nothing. Task 1's fixture must span working days.
4. **The probe running against a page with thousands of text leaves** — the leave chart has one per column per member. The probe must return failures and a summary, not every leaf, or a sweep will not fit in a session.
5. **The sweep's single login being spent by the wrong test** — the probe's test must use a page that needs no session (`/login`), or the suite's seventeenth login becomes the eighteenth and the suite fails on a 429 rather than on a defect.

---

## File Structure

| File | Responsibility |
|---|---|
| `cmd/seed/main.go` | The fixture seeder. `main()` parses the database path; `seed()` does the writing and is what the test calls. |
| `cmd/seed/main_test.go` | Pins the shape of the fixture. |
| `.claude/skills/ui-audit/SKILL.md` | The procedure. Front-matter name `ui-audit`. |
| `.claude/skills/ui-audit/reference.md` | The catalogue of what to look for, by axis. |
| `.claude/skills/ui-audit/scripts/probe.js` | The measurement script. A classic script (not a function) that returns the JSON contract below. |
| `internal/e2e/probe_test.go` | Proves the probe finds what it should. Uses `/login`, so it spends no rate-limit token. |
| `internal/web/ui_audit_skill_test.go` | Proves every route the skill lists is a route the app serves. |
| `AGENTS.md` | One pointer to the skill, beside the `testing-synctest` pointer. |
| `README.md` | One line about `cmd/seed` in the development section. |

### The probe's JSON contract

The probe is injected with `format: "script"` and returns exactly this shape:

```json
{
  "url": "/",
  "viewport": {"width": 375, "height": 780},
  "summary": {
    "textNodes": 812,
    "worstContrast": 1.12,
    "smallestTextPx": 10.4,
    "sideScroll": false
  },
  "failures": {
    "contrast": [
      {"text": "HAT today", "cls": "hat-banner-header-label", "fg": "rgb(109, 40, 217)",
       "bg": "rgb(118, 75, 162)", "ratio": 1.12, "need": 4.5, "fontSize": 10.4,
       "box": [308, 692, 826, 16]}
    ],
    "smallText": [{"text": "W52", "cls": "leave-gantt-column-label", "fontSize": 10.56}],
    "overflowViewport": [{"tag": "SPAN", "cls": "button", "text": "Mark on-site", "right": 427, "over": 52}],
    "overflowCard": [{"tag": "BUTTON", "cls": "button", "text": "Mark on-site", "cardRight": 351, "over": 76}],
    "longMeasure": [{"sel": ".content p", "charsPerLine": 152}],
    "smallTargets": [{"tag": "BUTTON", "cls": "button", "text": "Edit", "w": 18, "h": 18}]
  }
}
```

Every array is present and may be empty. `box` is `[left, top, right, bottom]` in CSS pixels, relative to the document (so add the scroll offset).

---

### Task 1: The fixture seeder

**Files:**
- Create: `cmd/seed/main.go`
- Create: `cmd/seed/main_test.go`

**Interfaces:**
- Consumes:
  - `func (db *database.DB) AddTeamMember(ctx context.Context, name, email string, birthdate *time.Time) (string, error)` — `internal/database/db.go:342`
  - `func (db *database.DB) CreateLeaveProposal(ctx context.Context, p database.LeaveProposal) (string, error)` — `internal/database/leave_proposals.go:77`
  - `func (db *database.DB) CreateWFHRequest(ctx context.Context, memberID, date string) (*database.WFHRequest, error)` — `internal/database/wfh_crud.go:16`
  - `func (db *database.DB) CreateApprovedRecurringWFHRequest(ctx context.Context, memberID, date string, settledAt time.Time) error` — `internal/database/wfh_recurring.go:19`
  - `func (db *database.DB) CreateHatSwap(ctx context.Context, requesterAssignmentID, targetAssignmentID, requesterMemberID, targetMemberID string) (string, error)` — `internal/database/hat_swaps.go:258`
  - `func (db *database.DB) GetAssignmentsByDateRange(ctx context.Context, startDate, endDate string) ([]database.RotaAssignment, error)` — `internal/database/rota.go:98`
  - `func NewEngine(db *database.DB) *Engine` and `func (e *Engine) GenerateSchedule(ctx context.Context, startDate, endDate time.Time) error` — `internal/rota/engine.go:161,180`
  - `database.LeaveProposal{MemberID, StartDate, EndDate, LeaveType, Status, CreatedBy}` — `internal/database/leave_proposals.go:53`. The statuses the schema allows are `proposed`, `approved`, `denied`, `cancelled` (`internal/database/sqlc/schema.sql:44`).
- Produces: `func seed(db *database.DB, today time.Time) error` in package `main` — the test calls it directly. `main()` takes the database path as its first argument and calls `seed` with `time.Now().UTC()`.

- [ ] **Step 1: Branch, and commit the spec and the plan with it**

The skill is separate work from the audit fixes, so it gets its own branch off
`main` — the fixes stay on `fix/visual-audit-eighteenth`:

```bash
git checkout main
git checkout -b feat/ui-audit-skill
git add docs/superpowers/specs/2026-12-24-ui-audit-skill-design.md \
        docs/superpowers/plans/2026-12-24-ui-audit-skill.md
git commit -m "docs: the interface audit skill, and its plan"
```

- [ ] **Step 2: Write the failing test**

`cmd/seed/main_test.go`, package `main`. Follow `cmd/backup_test.go`: a `setupSeedTestDB(t)` helper that sets `MIGRATIONS_PATH` to the repository's `migrations` directory (via `runtime.Caller(0)`) and opens `database.New` on a `t.TempDir()` path.

```go
func TestSeed_ProducesAFixtureWorthLookingAt(t *testing.T) {
	db := setupSeedTestDB(t)
	ctx := context.Background()

	require.NoError(t, seed(db, time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)))

	members, err := db.GetAllTeamMembers(ctx)
	require.NoError(t, err)
	assert.Len(t, members, 10)
	assert.Equal(t, "dev@example.com", members[0].Email, "the first member must be the dev user, so the fake login makes it the admin")

	proposals, err := db.GetLeaveProposals(ctx)
	require.NoError(t, err)
	// one proposal in each of the four statuses the schema allows
	statuses := map[string]bool{}
	for _, p := range proposals {
		statuses[p.Status] = true
	}
	for _, want := range []string{"proposed", "approved", "denied", "cancelled"} {
		assert.True(t, statuses[want], "a %s leave proposal must exist", want)
	}

	rows, err := db.GetWFHRequestsByMember(ctx, members[0].ID)
	require.NoError(t, err)
	assert.NotEmpty(t, rows, "the dev member must have WFH rows, so the quota card and the on-site picker have something to show")

	assignments, err := db.GetAssignmentsByDateRange(ctx, "2026-12-24", "2027-01-07")
	require.NoError(t, err)
	assert.NotEmpty(t, assignments, "the matrix must have rows to show")
}
```

The exact names of `GetAllTeamMembers`, `GetLeaveProposals` and `GetWFHRequestsByMember` are the ones the database package already exports — check them against `internal/database/*.go` before writing the call, and use the exported names as they are.

- [ ] **Step 3: Run the test to verify it fails**

Run: `go test ./cmd/seed/ -run TestSeed_ProducesAFixtureWorthLookingAt -v`
Expected: FAIL to build — `undefined: seed`.

- [ ] **Step 4: Implement `seed`**

`cmd/seed/main.go`, package `main`. `main()` takes the database path as `os.Args[1]`, opens `database.New(path)`, calls `seed(db, time.Now().UTC())`, and exits non-zero on error. `seed` does, in order:

1. **Ten members.** `dev@example.com` first (named "Development User"), then Alice, Bob, Carol, David, Erin, Frank, Grace, Henry, Isabel, Jack with emails `alice@example.com` … `jack@example.com`. Two of them get a birthdate (so the birthday banner renders) and three get recurring WFH weekdays through `SetTeamMemberRecurringWFHDays`.
2. **Leave proposals.** Four, one per status, spread over the next two weeks, for two different members, with `LeaveType` `vacation` (and one `sick`). `CreatedBy` is the dev member's id.
3. **WFH rows.** For the dev member: an approved recurring row three days out and an approved ad-hoc row through `CreateWFHRequest` followed by a status update to `approved`; plus one withdrawn row so the WFH list shows a withdrawn state.
4. **The rota.** `rota.NewEngine(db).GenerateSchedule(ctx, today, today.AddDate(0, 0, 14))` — the fourteen days the dashboard matrix shows.
5. **The swap.** Read the assignments back with `GetAssignmentsByDateRange` over the same fourteen days, pick two assignments on different dates belonging to different members, and `CreateHatSwap` between them, so the swaps page has a pending row. If the rota produced no assignments (a holiday week), skip the swap rather than failing the seed.

The dates are relative to the `today` argument, and every date that must be a working day is advanced to the next weekday. Write the helper `nextWeekday(t time.Time) time.Time` for that.

- [ ] **Step 5: Run the test to verify it passes**

Run: `go test ./cmd/seed/ -v`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add cmd/seed/
git commit -m "feat(seed): a fixture worth looking at"
```

---

### Task 2: The probe

**Files:**
- Create: `.claude/skills/ui-audit/scripts/probe.js`
- Create: `internal/e2e/probe_test.go`

**Interfaces:**
- Consumes: the probe's JSON contract above. The test reads the probe from `../../.claude/skills/ui-audit/scripts/probe.js` relative to the `internal/e2e` package directory.
- Produces: `.claude/skills/ui-audit/scripts/probe.js` — a classic script (the browser tool's `format: "script"`), not a function. It reads `location`, `getComputedStyle` and the DOM, and returns the JSON contract. It never throws: a failure inside it returns an object with an `error` key.

- [ ] **Step 1: Write the failing test**

`internal/e2e/probe_test.go`, build tag `e2e` (the package's convention — copy the build tag line from `internal/e2e/setup_test.go`). The test uses `/login`, which needs no session, so it spends no rate-limit token:

```go
func TestProbe_FindsWhatItShould(t *testing.T) {
	ctx, cancel := harness.browserContext(t)
	defer cancel()

	probe, err := os.ReadFile(filepath.Join("..", "..", ".claude", "skills", "ui-audit", "scripts", "probe.js"))
	require.NoError(t, err)

	if err := chromedp.Run(
		ctx,
		chromedp.Navigate(harness.BaseURL+"/login"),
		chromedp.WaitReady(`body`, chromedp.ByQuery),
		// Two deliberately broken elements: unreadable text, and text
		// too small to read.
		chromedp.Evaluate(`(() => {
			const bad = document.createElement('div');
			bad.innerHTML = '<span id="probe-bad-contrast" style="color:#bbbbbb;background:#ffffff;font-size:16px">bad</span>' +
				'<span id="probe-small-text" style="color:#333333;background:#ffffff;font-size:9px">small</span>';
			document.body.appendChild(bad);
		})()`, nil),
	); err != nil {
		t.Fatalf("prepare the page: %v", err)
	}

	var out struct {
		Summary struct {
			TextNodes       int     `json:"textNodes"`
			WorstContrast   float64 `json:"worstContrast"`
			SmallestTextPx  float64 `json:"smallestTextPx"`
			SideScroll      bool    `json:"sideScroll"`
		} `json:"summary"`
		Failures struct {
			Contrast []struct {
				Text string  `json:"text"`
				Ratio float64 `json:"ratio"`
				Need  float64 `json:"need"`
			} `json:"contrast"`
			SmallText []struct {
				Text     string  `json:"text"`
				FontSize float64 `json:"fontSize"`
			} `json:"smallText"`
		} `json:"failures"`
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(string(probe), &out)); err != nil {
		t.Fatalf("run the probe: %v", err)
	}

	assert.Positive(t, out.Summary.TextNodes)
	assert.Less(t, out.Summary.WorstContrast, 4.5, "the deliberately unreadable text must be the worst on the page")
	assert.Less(t, out.Summary.SmallestTextPx, 12)

	found := false
	for _, c := range out.Failures.Contrast {
		if c.Text == "bad" {
			found = true
			assert.Equal(t, 4.5, c.Need)
		}
	}
	assert.True(t, found, "the probe must report the unreadable span")

	found = false
	for _, s := range out.Failures.SmallText {
		if s.Text == "small" {
			found = true
			assert.Equal(t, 9.0, s.FontSize)
		}
	}
	assert.True(t, found, "the probe must report the too-small span")
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test -tags=e2e -count=1 -run TestProbe_FindsWhatItShould -v ./internal/e2e/`
Expected: FAIL — `no such file or directory` for the probe.

- [ ] **Step 3: Write the probe**

`.claude/skills/ui-audit/scripts/probe.js`. A classic script that returns the contract. It must:

- Walk every text leaf (an element with no element children and some text), and for each: the computed colour, font size and weight, the **composited** background behind it (walk the ancestor chain, compositing `background-color` values with their alpha, and stopping at the first ancestor with a `linear-gradient` background image, whose colour stops are the candidate backgrounds), the contrast ratio, and the bounding box.
- Report a contrast failure when the ratio is under **4.5:1**, or under **3:1** for large text (24px, or 18.66px bold). The `need` field carries the threshold that applied.
- Report text under **12px**.
- Report any element whose right edge passes the window's width with no scrollable ancestor to clip it (`overflowViewport`), and any element whose right edge passes the right edge of its nearest `.card` ancestor (`overflowCard`).
- Measure the measure: for every paragraph over 200 characters, count the characters that fit on one line with a canvas, and report any over **90**.
- Report interactive elements (button, a, input, select) under **24×24**.
- Return only the failures and the summary: `textNodes`, `worstContrast`, `smallestTextPx`, `sideScroll`.

Every array is always present. The script never throws: wrap the body in a try/catch and return `{"error": String(e)}` on failure.

- [ ] **Step 4: Run the test to verify it passes**

Run: `go test -tags=e2e -count=1 -run TestProbe_FindsWhatItShould -v ./internal/e2e/`
Expected: PASS.

- [ ] **Step 5: Run the whole browser suite to prove no rate-limit token was spent**

Run: `go test -tags=e2e -count=1 ./internal/e2e/...`
Expected: PASS, and the suite finishes in about the same time as before (the new test adds a browser, not a login).

- [ ] **Step 6: Commit**

```bash
git add .claude/skills/ui-audit/scripts/probe.js internal/e2e/probe_test.go
git commit -m "feat(ui-audit): the probe measures a rendered page"
```

---

### Task 3: The skill

**Files:**
- Create: `.claude/skills/ui-audit/SKILL.md`
- Create: `.claude/skills/ui-audit/reference.md`
- Create: `internal/web/ui_audit_skill_test.go`

**Interfaces:**
- Consumes: the probe's JSON contract (Task 2); `cmd/seed` (Task 1).
- Produces: `.claude/skills/ui-audit/SKILL.md` with front matter `name: ui-audit` and a description naming the triggers ("audit the interface", "visual review", "check the pages look right"). Its page table lists these routes, and no others:

  ```
  /  /login  /help  /leave/report  /leave/report-sick  /leave/impact  /leave/manage
  /leave/requests  /admin/leave/queue  /wfh  /wfh/request  /wfh/swap/inbox
  /admin/wfh  /admin/dates  /swaps  /calendar  /calendar/subscriptions  /team
  /schedule/generate
  ```

  and names `/admin/wfh/purge`, `/admin/database/backup` and `/admin/database/restore` as the last ones, if there is time.

- [ ] **Step 1: Write the failing test**

`internal/web/ui_audit_skill_test.go`, package `web`:

```go
// TestUISkillListsOnlyRealRoutes pins the skill's page list against
// the routes the app serves. A route the skill lists that the app
// does not serve is a page the audit would look for and not find.
func TestUISkillListsOnlyRealRoutes(t *testing.T) {
	skill, err := os.ReadFile(filepath.Join("..", "..", ".claude", "skills", "ui-audit", "SKILL.md"))
	require.NoError(t, err)

	routes, err := os.ReadFile(filepath.Join("routes.go"))
	require.NoError(t, err)

	for _, route := range skillRoutes(string(skill)) {
		assert.Contains(t, string(routes), `"`+route+`"`,
			"the skill lists %s, which the app does not serve", route)
	}
}
```

`skillRoutes` extracts the routes from the skill's page table: every back-quoted path that starts with `/`. Write it as a small helper in the same file.

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test ./internal/web/ -run TestUISkillListsOnlyRealRoutes -v`
Expected: FAIL — `no such file or directory` for `SKILL.md`.

- [ ] **Step 3: Write `SKILL.md`**

`.claude/skills/ui-audit/SKILL.md`. Front matter, then the procedure in four movements, in the shape of `ponytail-audit`'s skill:

1. **Map first.** The page list (the routes above), the three viewports, the theme (standard only), what data each page needs.
2. **Stand it up with data.** The commands, in order:
   - `go build -o /tmp/madhatter-ui-audit .`
   - `mkdir -p .tmp/visual-audit/<run>` and `DATABASE_PATH` — hmm, no: the server's database path is its working directory, so the skill runs the server with its working directory set to the run directory, exactly as `internal/e2e/setup_test.go:126-148` does.
   - `go run ./cmd/seed <run-dir>/support_rota.db`
   - start the server: `<binary> serve <port> --development` with the working directory set to the run directory and the environment `SESSION_SECRET`, `CSRF_ENABLED=false`, `CHRISTMAS_THEME_ENABLED=false`, `WFH_PURGE_ENABLED=false`, `WFH_SETTLEMENT_INTERVAL=24h`.
   - log in once, through `/auth/fake/login?user=dev%40example.com&state=dev-state` (the same URL the e2e harness uses, `internal/e2e/setup_test.go:409`), and keep the session for the whole sweep.
3. **Look at every page, at every viewport.** For each page: set the viewport (`emulate` for the phone — `resize_page` will not go below about 500px), navigate, take a full-page screenshot to `.tmp/visual-audit/<run>/<page>.<width>.png`, run the probe by path with its JSON written to `.tmp/visual-audit/<run>/<page>.<width>.json`, then **read the screenshot**. The probe finds the numbers; the screenshot finds the rest. A contrast failure is confirmed in the screenshot before it becomes a finding.

   Two pages have states worth a look beyond the plain sweep, checked when the agent is already on the page: the leave chart's zoom levels (`?zoom=day|week|month|quarter`) lay the same data out four ways, and on a phone the navigation collapses behind a Menu button.
4. **Report.** In `ponytail-audit`'s format: "What this app does", then **Must fix** / **Should fix** / **Nice to have**, numbered across the groups, each finding with what this is, the problem, the fix, and what happens if it is skipped; then a one-line verdict and what was not checked. The report names the commit, the run date and whether the tree was dirty.

- [ ] **Step 4: Write `reference.md`**

`.claude/skills/ui-audit/reference.md` — the catalogue, one section per axis: readability, alignment, overflow, space, colour, behaviour. Each entry says what to look for, the case that proves it, and the smallest fix. Name the thresholds the probe uses so the two agree (4.5:1 / 3:1, 12px, 90 characters, 24×24), and say plainly that the probe's numbers are screens to be confirmed, not verdicts.

- [ ] **Step 5: Run the test to verify it passes**

Run: `go test ./internal/web/ -run TestUISkillListsOnlyRealRoutes -v`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add .claude/skills/ui-audit/SKILL.md .claude/skills/ui-audit/reference.md internal/web/ui_audit_skill_test.go
git commit -m "feat(ui-audit): the skill, and the catalogue it reads"
```

---

### Task 4: The wiring

**Files:**
- Modify: `AGENTS.md` — beside the `testing-synctest` pointer (line 210), add a pointer to the skill.
- Modify: `README.md` — one line about `cmd/seed` in the development section.

**Interfaces:**
- Consumes: everything above.
- Produces: nothing the next task needs.

- [ ] **Step 1: Point AGENTS.md at the skill**

Add, beside the `testing-synctest` pointer:

```markdown
- See `.claude/skills/ui-audit/SKILL.md` for the interface audit: it stands the app up with a fixture, sweeps every page at three viewports, and reports the findings ranked. Run it before a release and after a change that touches the interface.
```

- [ ] **Step 2: Mention the seeder in the README**

In the development section, one line: `go run ./cmd/seed <path>` writes the fixture the interface audit uses, so an audit can be run against a known state.

`cmd/seed` is a separate program, not a subcommand of the product's CLI, so the "new CLI subcommand" trigger in `AGENTS.md` does not apply and `CONSOLIDATED_REFERENCE.md` is not touched.

- [ ] **Step 3: Make the skill loadable in this session**

```bash
ln -sfn /Users/inful/Code/local/madhatter/.claude/skills/ui-audit ~/.config/opencode/skills/ui-audit
```

This is a machine-local step, not a commit. The repository does not depend on it: `AGENTS.md` points at the skill, so an agent working in this checkout finds it either way.

- [ ] **Step 4: Run the whole gate**

```bash
go test -count=1 ./...
go test -tags=e2e -count=1 ./internal/e2e/...
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.12.2 run --timeout=10m
go run mvdan.cc/gofumpt@v0.7.0 -l .
```

Expected: all pass, golangci-lint reports 0 issues, gofumpt lists nothing.

- [ ] **Step 5: Commit**

```bash
git add AGENTS.md README.md
git commit -m "docs: point at the interface audit"
```

---

## Execution order

Task 1 (the seeder) and Task 2 (the probe) are independent and can be done in either order. Task 3 needs both. Task 4 needs all three.
