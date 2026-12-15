# The leave Gantt: a two-line header, and no year view — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give the leave Gantt's header a second line — the period above the column, above the column — where both lines link between resolutions and keep the reader's place, and drop the year view.

**Architecture:** The axis, the columns and the bars do not change. The header gains a row of *period* cells, built in Go by grouping the columns by the next coarser period, laid out as a second CSS grid over the same track width. Each period and each column carries an `id` derived from the period's first day, so a link to a period lands on the same period at another level.

**Tech Stack:** Go 1.25, `html/template`, Bulma 0.9.4, plain CSS in `internal/web/assets/css/matrix.css`.

**Spec:** `docs/superpowers/specs/2026-12-15-leave-gantt-two-line-header-design.md`

## Global Constraints

- The levels are exactly `day`, `week`, `month`, `quarter` — in that order in the links. `week` is the default; an unrecognised value, `year` included, falls back to it and never fails the page.
- Row 1 holds the period above the column and links **up** one level; row 2 holds the column's own label and links **down** one level. At the day level the row-2 labels are plain text; at the quarter level the row-1 labels are plain text. No dead links.
- Every period cell and every column cell carries `id="gantt-<level>-<the period's first day>"` — the level is the period's own level, so a page's two rows never share an id and the same period has the same id at every level. A cell's own anchor is the fragment its link carries.
- Week numbers are ISO: 14 December 2026 is `W51`, 28 December 2026 is `W53`, 4 January 2027 is `W01`.
- The links keep the page's own query parameters (`?status=` on `/leave/requests`) and never the flash payload — the same rule the zoom buttons follow.
- The axis, the columns' proportionality, the bars and the coverage numbers do not change. The zoom buttons stay, with one fewer.
- No new dependency, no JavaScript, no cookie, no environment variable.
- Conventional commits, one per task. `golangci-lint run` and `go test ./...` must pass before each commit. Comments end with a period.

## Review Focus

Five things the spec implies that no single task's tests would otherwise catch:

1. **The ISO year boundary** — the week number rolls from W53 to W01 while the calendar year has not.
2. **`?zoom=year`** — an old bookmark must render the week view, not error and not a blank chart.
3. **A period at the horizon's edge** — the last period is clipped, and its cell must still sit over its columns.
4. **The anchor landing under the sticky member column** — a fragment target with no `scroll-margin-left` scrolls behind the member column. Visual; the browser check covers it.
5. **The gridline overlay crossing row 1** — the overlay spans the whole chart, so row 1 needs an opaque background above it. Visual; the browser check covers it.

---

## File Structure

| File | Responsibility after this change |
|---|---|
| `internal/web/leave_gantt.go` | The levels (four of them), the column builder, the period builder, the anchors. |
| `internal/web/leave_proposal_handlers.go`, `internal/web/leave_requests.go` | Fill the period links with the page's path and its own query parameters. |
| `internal/web/templates/leave_gantt.html` | The two-row header. |
| `internal/web/assets/css/matrix.css` | The period grid, the opaque period row, the scroll margin. |
| `internal/web/leave_gantt_test.go` | Tests for the levels, the periods, the anchors, the links, the rendering. |

---

### Task 1: The levels without the year

**Files:**
- Modify: `internal/web/leave_gantt.go`, `internal/web/leave_gantt_test.go`

**Interfaces:**
- Consumes: nothing (existing code).
- Produces: `ganttZoom` with four constants — `ganttZoomDay`, `ganttZoomWeek`, `ganttZoomMonth`, `ganttZoomQuarter` — `ganttZoomDefault` (week), `ganttZoomLevels` in that order, and `parseGanttZoom`, which returns the default for anything it does not know, `year` included.

- [ ] **Step 1: Write the failing test**

  ```go
  func TestGanttZoomLevels(t *testing.T) {
      require.Equal(t, []ganttZoom{ganttZoomDay, ganttZoomWeek, ganttZoomMonth, ganttZoomQuarter}, ganttZoomLevels)
      require.Equal(t, ganttZoomWeek, parseGanttZoom("year"), "the year view is gone")
      require.Equal(t, ganttZoomWeek, parseGanttZoom("fortnight"))
  }
  ```

- [ ] **Step 2: Run it to verify it fails**

  Run: `go test ./internal/web -run TestGanttZoomLevels -v`
  Expected: FAIL — `ganttZoomYear` still exists and `ganttZoomLevels` still lists it.

- [ ] **Step 3: Remove the year level**

  In `internal/web/leave_gantt.go`: drop the `ganttZoomYear` constant, the `ganttYearWidthRem` width, the year case from `baseWidthRem`, from `unit`, from `ganttPeriodOrigin`, from `ganttPeriodLabels` and from `ganttPeriodKey`, and take it out of `ganttZoomLevels`. `parseGanttZoom` keeps its existing shape — it matches against `ganttZoomLevels`, so `year` falls through to the default with no change.

- [ ] **Step 4: Update the tests that name the year**

  `TestGanttBuildAxis_QuarterAndYearLevels` loses its year half; give the quarter half the assertions it had. `TestGanttZoomLabels` and `TestParseGanttZoom` lose their year cases. The exhaustiveness linter is satisfied by dropping the case: the constant is gone, so the switches no longer need it.

- [ ] **Step 5: Run the package tests**

  Run: `go test ./internal/web -v`
  Expected: PASS.

- [ ] **Step 6: Commit**

  ```bash
  git add internal/web/leave_gantt.go internal/web/leave_gantt_test.go
  git commit -m "feat(web): drop the Gantt's year view"
  ```

---

### Task 2: The period row's data

**Files:**
- Modify: `internal/web/leave_gantt.go`, `internal/web/leave_gantt_test.go`

**Interfaces:**
- Consumes: `ganttZoom`, `ganttColumn`, `ganttAxis`, `ganttBuildAxis` (existing).
- Produces:

  ```go
  // ganttPeriod is one cell of the header's first row: the period above
  // a run of columns, and where clicking it goes.
  type ganttPeriod struct {
      // Label is the cell's text: "W51", "December", "Q4", "2026".
      Label string
      // Title is the tooltip.
      Title string
      // Anchor is the id the cell carries, and the fragment a link to
      // it carries: "gantt-week-2026-12-14".
      Anchor string
      // Level is the zoom the cell links to, empty when the period has
      // nowhere to go.
      Level ganttZoom
      // Href is filled in by the handler, which knows the page.
      Href string
      // Left and Width place the cell over its columns, as a percentage
      // of the axis.
      Left  float64
      Width float64
  }
  ```

  `ganttColumn` gains `Anchor string`, `Level ganttZoom` (the level **below**, empty at the day level) and `Href string`. `leaveGantt` gains `Periods []ganttPeriod` and `PeriodTemplate string` (the CSS grid template for the period row).

- [ ] **Step 1: Write the failing tests**

  ```go
  func TestGanttPeriods_DayLevel(t *testing.T) {
      from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
      axis := ganttAxisFor(t, ganttZoomDay, from, 12)

      require.Equal(t, "W51", axis.Periods[0].Label, "the week above the first days")
      require.Equal(t, "gantt-week-2026-12-14", axis.Periods[0].Anchor)
      require.Equal(t, ganttZoomWeek, axis.Periods[0].Level, "row 1 goes up")
      require.Equal(t, "15", axis.Columns[0].Short)
      require.Empty(t, axis.Columns[0].Level, "nothing below the day view")
      require.Equal(t, "gantt-day-2026-12-15", axis.Columns[0].Anchor)
  }

  func TestGanttPeriods_WeekLevel(t *testing.T) {
      from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
      axis := ganttAxisFor(t, ganttZoomWeek, from, 12)

      require.Equal(t, "December", axis.Periods[0].Label)
      require.Equal(t, ganttZoomMonth, axis.Periods[0].Level)
      require.Equal(t, "W51", axis.Columns[0].Short, "row 2 is the ISO week")
      require.Equal(t, ganttZoomDay, axis.Columns[0].Level, "row 2 goes down")
      require.Equal(t, "gantt-week-2026-12-14", axis.Columns[0].Anchor)
  }

  func TestGanttPeriods_ISOWeekNumber(t *testing.T) {
      from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
      axis := ganttAxisFor(t, ganttZoomWeek, from, 12)

      require.Equal(t, "W53", ganttColumnOf(t, axis, "2026-12-28").Short)
      require.Equal(t, "W01", ganttColumnOf(t, axis, "2027-01-04").Short, "the ISO year rolls before the calendar year")
  }

  func TestGanttPeriods_TileTheAxis(t *testing.T) {
      from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
      axis := ganttAxisFor(t, ganttZoomDay, from, 12)

      total := 0.0
      for _, period := range axis.Periods {
          total += period.Width
      }
      require.InDelta(t, 100.0, total, 0.01, "the periods fill the axis")
      require.InDelta(t, axis.Columns[0].Left, axis.Periods[0].Left, 0.0001, "a period starts where its first column does")
  }
  ```

  `ganttAxisFor` needs to return the axis with its `Periods` filled; `ganttColumnOf` keeps its shape.

- [ ] **Step 2: Run them to verify they fail**

  Run: `go test ./internal/web -run TestGanttPeriods -v`
  Expected: FAIL — `axis.Periods` does not exist.

- [ ] **Step 3: Build the periods**

  In `ganttBuildAxis`, after the columns are built:

  1. For each column, compute the period above it — the next coarser level's period of the column's first working day — and its key (`ganttPeriodOrigin` at the coarser level, formatted `2006-01-02`).
  2. Group consecutive columns that share a key. Each group becomes one `ganttPeriod`: `Left` is the first column's `Left`, `Width` the sum of the group's widths, `Anchor` is `"gantt-" + the coarser level + "-" + key`.
  3. The label and title come from the coarser level's own labelling: `W<ISO week>` (zero-padded, from `time.Time.ISOWeek()`), the full month name, `Q<n>`, or the year.
  4. `Level` is the coarser zoom, or empty for the quarter level's year row.
  5. Each column gets its own `Anchor` (`"gantt-" + its own level + "-" + the column's period start`), its `Level` (the zoom below, empty at the day level), and its new `Short`: the ISO week at the week level, unchanged at the day, month and quarter levels.

  The columns' `Period` / `NewPeriod` fields lose their job — the period row carries that label now. Leave them populated; the template stops rendering them.

  `ganttPeriodTemplate(periods []ganttPeriod) string` builds the CSS grid template for the row: `repeat(N, <pct>%)` when every period is the same width, one percentage each otherwise.

- [ ] **Step 4: Run the tests to verify they pass**

  Run: `go test ./internal/web -run TestGanttPeriods -v`
  Expected: PASS.

- [ ] **Step 5: Commit**

  ```bash
  git add internal/web/leave_gantt.go internal/web/leave_gantt_test.go
  git commit -m "feat(web): the Gantt's header knows the period above each column"
  ```

---

### Task 3: The links and the two-line header

**Files:**
- Modify: `internal/web/leave_proposal_handlers.go`, `internal/web/leave_requests.go`
- Modify: `internal/web/templates/leave_gantt.html`, `internal/web/assets/css/matrix.css`
- Test: `internal/web/leave_gantt_test.go`

**Interfaces:**
- Consumes: `ganttPeriod`, the columns' `Anchor`/`Level`, `ganttPeriodTemplate` (Task 2); `ganttZoomLinks` and its `keep` argument (existing).
- Produces: the period and column hrefs, and the two-row header markup.

- [ ] **Step 1: Write the failing render tests**

  ```go
  func TestLeaveGantt_RendersThePeriodRow(t *testing.T) {
      // Arrange — an admin, one pending request, the day view.
      ctx := context.Background()
      db, h, cleanup := setupGuidanceHandler(t)
      defer cleanup()
      aliceID := addGuidanceMember(t, db, "Alice")
      createTestProposal(t, db, aliceID, "2027-03-01", "2027-03-02")

      // Act
      req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin/leave/queue?zoom=day", nil)
      req = withUser(req, "admin@example.com", "Admin", true)
      rr := httptest.NewRecorder()
      h.handleLeaveProposalQueue(rr, req)

      // Assert — the period row links up, the day row is plain text.
      require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
      body := rr.Body.String()
      require.Contains(t, body, "leave-gantt-periods")
      require.Contains(t, body, `id="gantt-week-2026-12-14"`)
      require.Contains(t, body, "zoom=week#gantt-week-2026-12-14", "the period links up, to that period")
      require.Contains(t, body, "--gantt-periods:")
      require.NotContains(t, body, `class="leave-gantt-column-label" href`, "the day row is not a link")
  }
  ```

  Add the same shape for the week level (row 1 links to the month view, row 2 links to the day view) and the quarter level (row 1 is plain text, row 2 links to the month view).

- [ ] **Step 2: Run them to verify they fail**

  Run: `go test ./internal/web -run TestLeaveGantt_RendersThePeriodRow -v`
  Expected: FAIL — no period row in the body.

- [ ] **Step 3: Fill the hrefs in the two handlers**

  In `handleLeaveProposalQueue` and `handleLeaveRequests`, after the chart is built, fill the period and column hrefs the way `ZoomLevels` is filled — with the page's path and the page's own query parameters, never the flash payload:

  ```go
  gantt.FillPeriodLinks("/admin/leave/queue", r.URL.Query())
  ```

  `FillPeriodLinks(path string, keep url.Values)` sets `Href` on every period and every column whose `Level` is set: the path, the level, and the cell's anchor as the fragment. Cells with an empty `Level` keep an empty `Href`.

- [ ] **Step 4: Render the two rows**

  In `internal/web/templates/leave_gantt.html`, the head's second cell holds two stacked rows:

  ```html
  <div class="leave-gantt-head-rows">
      <div class="leave-gantt-periods">
          {{range .Periods}}
          <div class="leave-gantt-period" id="{{.Anchor}}" style="{{ganttStyle .Left .Width}}"
               title="{{.Title}}">
              {{if .Href}}<a href="{{.Href}}">{{.Label}}</a>{{else}}<span>{{.Label}}</span>{{end}}
          </div>
          {{end}}
      </div>
      <div class="leave-gantt-columns">
          {{range .Columns}}
          <div class="leave-gantt-column{{if .BelowFloor}} below-floor{{end}}{{if .Today}} is-today{{end}}"
               id="{{.Anchor}}" title="…the existing tooltip…">
              {{if .Href}}<a class="leave-gantt-column-label" href="{{.Href}}">{{.Short}}</a>
              {{else}}<span class="leave-gantt-column-label">{{.Short}}</span>{{end}}
              <span class="leave-gantt-column-count">{{.OnSite}}</span>
              {{if .Pending}}<span class="leave-gantt-column-pending" …>{{.Pending}}</span>{{end}}
          </div>
          {{end}}
      </div>
  </div>
  ```

  The chart element carries both templates: `style="{{ganttAxisStyle .TrackWidth .ColumnTemplate}}"` gains the period template as a third value — extend `ganttAxisStyle` to take it and emit `--gantt-periods: …`.

- [ ] **Step 5: Lay the rows out**

  In `internal/web/assets/css/matrix.css`:

  ```css
  /* The period row sits above the column row, on its own grid over
     the same track width, so a period cell covers exactly its
     columns. */
  .leave-gantt-periods {
      display: grid;
      grid-template-columns: var(--gantt-periods);
      width: var(--gantt-track-width);
      /* The gridline overlay spans the chart, so the period row has to
         be opaque and above it. */
      position: relative;
      z-index: 1;
      background: #fff;
  }

  .leave-gantt-period {
      border-left: 1px solid #eef2f7;
      padding: 0.2rem 0;
      text-align: center;
      font-size: 0.7rem;
      font-weight: 700;
      color: #334155;
  }

  /* A link into the chart must land beside the sticky member column,
     not under it. */
  .leave-gantt-period,
  .leave-gantt-column {
      scroll-margin-left: 11rem;
  }
  ```

  The existing `.leave-gantt-head` grid (`11rem auto`) stays; its second cell becomes `.leave-gantt-head-rows`.

- [ ] **Step 6: Run the tests to verify they pass**

  Run: `go test ./internal/web -v`
  Expected: PASS.

- [ ] **Step 7: Look at the page**

  Run `go build -o support-rota && ./support-rota serve 8080 --development`, open `/admin/leave/queue`, and step through the four levels. Check that a period cell sits exactly over its columns, that the gridlines do not cross the period row, that clicking a period keeps the reader's place, and that the fragment target lands beside the member column.

- [ ] **Step 8: Commit**

  ```bash
  git add internal/web/leave_proposal_handlers.go internal/web/leave_requests.go \
          internal/web/templates/leave_gantt.html internal/web/assets/css/matrix.css \
          internal/web/leave_gantt_test.go
  git commit -m "feat(web): the Gantt's two-line header, and links that keep the reader's place"
  ```

---

### Task 4: The documentation

**Files:**
- Modify: `README.md`, `internal/web/templates/help.html`, `docs/LEAVE_PROPOSALS.md`

- [ ] **Step 1: Update the README**

  The leave-requests bullet: the levels are now day, week, month and quarter, and the header's top line names the period above each column. A sentence says the labels are links that change the resolution and keep the reader's place.

- [ ] **Step 2: Update the in-app help**

  The leave section: the same four levels, and one sentence on the header's two lines being links.

- [ ] **Step 3: Update the leave proposals doc**

  The routes table: `?zoom=day|week|month|quarter` (default `week`; an unrecognised value shows the week view). "The leave Gantt": four levels, the two header lines, the ISO week numbers, and that a link carries the fragment of the period it names.

- [ ] **Step 4: Check every mention of the year level**

  Run: `grep -rn "quarter or year\|quarter, year\|zoom=year\|Year</a>" README.md CONSOLIDATED_REFERENCE.md docs/LEAVE_PROPOSALS.md internal/web/`
  Expected: no hits outside the historical specs under `docs/superpowers/`.

- [ ] **Step 5: Commit**

  ```bash
  git add README.md internal/web/templates/help.html docs/LEAVE_PROPOSALS.md
  git commit -m "docs: the Gantt's four levels and its two-line header"
  ```

---

## Self-Review

**Spec coverage.** The four levels and the `year` fallback (Task 1); the period row's data, the labels, the anchors and the period template (Task 2); the links, the two rows, the opaque period row and the scroll margin (Task 3); the wording (Task 4). The spec's "What goes" — the year level's constant, labels, width and tests — is Task 1 plus Task 2's relabelling.

**Gaps closed while writing.** The spec says the cells carry `id="gantt-period-<first day>"` but not that a *column* also needs one; Task 2 puts an anchor on every column, because a row-2 link down to the day view lands on the day view's period row, not on a column. The spec's "the period grid tiles the axis" is a test in Task 2, not a rendering assumption.

**Type consistency.** `ganttPeriod` (Task 2) carries `Level` and `Anchor`; `FillPeriodLinks` (Task 3) reads exactly those two and writes `Href`. The columns carry the same three fields under the same names, so one function fills both.

**Proportion.** Four tasks, each with its own test cycle; the largest is Task 3, which is the one that has to be seen.
