# The leave Gantt: a zoomable time axis — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let the reader pick the resolution of the leave Gantt — day, week, month, quarter or year — over the same planning horizon.

**Architecture:** One query parameter, `?zoom=`, on the two pages that render the Gantt. The chart's time axis runs from today to the horizon end and is cut into calendar-period columns whose widths are proportional to the days they cover, so a bar drawn to the day always lines up with the column edges. The zoom lives in the URL and is carried across the pages' own round-trips (the approve/deny redirects, the status filter).

**Tech Stack:** Go 1.25, `html/template`, Bulma 0.9.4, plain CSS in `internal/web/assets/css/matrix.css`.

**Spec:** `docs/superpowers/specs/2026-12-15-leave-gantt-zoom-design.md`

## Global Constraints

- The axis runs from **today** to the horizon end (`today + LEAVE_PLANNING_MONTHS`), cut into calendar-period columns. The first and the last column are clipped to that range — there is no dead space, and every column's numbers are computed over exactly the days it shows.
- A column's width is proportional to the days it covers; the columns' widths sum to the axis. A bar drawn to the day lines up with the column edges at every level.
- The window never changes: every level covers the whole horizon, so every pending request always has a bar and every request card is always on the page.
- `week` is the default level. An unknown `?zoom=` value falls back to it — it never fails the page.
- The chart's wording uses the level's noun ("the smallest on-site headcount of that month"), so the text and the CSS class names say `column`, not `week`.
- The guidance table under each request card stays day-by-day. The planning board (`/leave/planning`) is untouched.
- No new dependency, no JavaScript, no cookie, no environment variable.
- Conventional commits, one per task. `golangci-lint run` and `go test ./...` must pass before each commit.

## Review Focus

Five inputs the spec implies that no single task's tests would otherwise catch:

1. **A leave that started before today** — the axis starts at today, so the bar must be drawn from the axis's left edge, never at a negative position and never dropped.
2. **February, and a leap year** — the column widths must stay proportional (a 28-day month is narrower than a 31-day one) and the bars must still land on the right day.
3. **`?zoom=fortnight`** — an unknown level must still render the page, at the default level, with no error and no reflected junk in the URL.
4. **The admin's zoom after a decision** — approving or declining must return to the queue at the same resolution, not at the default.
5. **The gridlines and the column edges** — the header's columns and the lanes' vertical lines are two views of one template; if they disagree, every bar looks off by a few pixels.

---

## File Structure

| File | Responsibility after this change |
|---|---|
| `internal/web/leave_gantt.go` | The zoom type, the column builder, the coverage band and the chart struct — the Gantt's data. |
| `internal/web/leave_proposal_handlers.go` | The queue handler reads `?zoom=`; the approve/deny handlers carry it into the redirect. |
| `internal/web/leave_requests.go` | The requests handler reads `?zoom=`. |
| `internal/web/templates/leave_gantt.html` | The chart's markup: the zoom control, the column headers, the gridlines. |
| `internal/web/templates/leave_queue.html` | The request cards carry the zoom into the approve/deny forms. |
| `internal/web/templates/leave_requests.html` | The status filter carries the zoom. |
| `internal/web/assets/css/matrix.css` | The chart's layout: the track width, the column grid, the gridline overlay, the zoom buttons. |
| `internal/web/templates.go` | One new template helper for the chart element's style. |
| `internal/web/flash.go` | `SetFlash` keeps a query already on the redirect's base path. |

---

### Task 1: The zoom type, the parameter and the links

**Files:**
- Modify: `internal/web/leave_gantt.go`
- Test: `internal/web/leave_gantt_test.go`

**Interfaces:**
- Consumes: nothing (new code).
- Produces:
  ```go
  type ganttZoom string
  const (
      ganttZoomDay     ganttZoom = "day"
      ganttZoomWeek    ganttZoom = "week"
      ganttZoomMonth   ganttZoom = "month"
      ganttZoomQuarter ganttZoom = "quarter"
      ganttZoomYear    ganttZoom = "year"
      ganttZoomDefault           = ganttZoomWeek
  )
  var ganttZoomLevels = []ganttZoom{ganttZoomDay, ganttZoomWeek, ganttZoomMonth, ganttZoomQuarter, ganttZoomYear}

  func (z ganttZoom) unit() string          // "day" … "year"
  func (z ganttZoom) label() string         // "Day" … "Year"
  func (z ganttZoom) baseWidthRem() float64 // 1.4, 3.1, 5, 12, 24
  func parseGanttZoom(value string) ganttZoom

  type ganttZoomLink struct {
      Level  ganttZoom
      Label  string
      Href   string
      Active bool
  }
  func ganttZoomLinks(path string, current ganttZoom, keep url.Values) []ganttZoomLink
  ```

- [ ] **Step 1: Write the failing tests for the parameter and the links**

  In `internal/web/leave_gantt_test.go`:

  ```go
  func TestParseGanttZoom(t *testing.T) {
      cases := map[string]ganttZoom{
          "day": ganttZoomDay, "week": ganttZoomWeek, "month": ganttZoomMonth,
          "quarter": ganttZoomQuarter, "year": ganttZoomYear,
          "": ganttZoomWeek, "fortnight": ganttZoomWeek, "DAY": ganttZoomWeek,
      }
      for value, want := range cases {
          require.Equal(t, want, parseGanttZoom(value), "zoom=%q", value)
      }
  }

  func TestGanttZoomLabels(t *testing.T) {
      require.Equal(t, "day", ganttZoomDay.unit())
      require.Equal(t, "Quarter", ganttZoomQuarter.label())
      require.Equal(t, 3.1, ganttZoomWeek.baseWidthRem())
  }

  func TestGanttZoomLinks(t *testing.T) {
      keep := url.Values{"status": {"proposed"}, "zoom": {"week"}}
      links := ganttZoomLinks("/leave/requests", ganttZoomMonth, keep)

      require.Len(t, links, len(ganttZoomLevels))
      require.Equal(t, ganttZoomDay, links[0].Level)
      require.Equal(t, "Day", links[0].Label)
      require.True(t, links[2].Active, "the current level is marked")
      require.False(t, links[0].Active)

      day := links[0].Href
      require.Contains(t, day, "zoom=day")
      require.Contains(t, day, "status=proposed", "the other parameters survive")
      require.NotContains(t, day, "zoom=week", "the stale zoom is replaced")
      require.True(t, strings.HasPrefix(day, "/leave/requests?"))
  }
  ```

- [ ] **Step 2: Run the tests to verify they fail**

  Run: `go test ./internal/web -run 'TestParseGanttZoom|TestGanttZoom' -v`
  Expected: FAIL — `parseGanttZoom`, `ganttZoomLevels`, `ganttZoomLinks` are undefined.

- [ ] **Step 3: Implement the zoom type**

  In `internal/web/leave_gantt.go`:

  ```go
  // ganttZoom is the unit of the chart's time axis: one column is one
  // day, one week, one month, one quarter or one year.
  type ganttZoom string

  const (
      ganttZoomDay     ganttZoom = "day"
      ganttZoomWeek    ganttZoom = "week"
      ganttZoomMonth   ganttZoom = "month"
      ganttZoomQuarter ganttZoom = "quarter"
      ganttZoomYear    ganttZoom = "year"

      // ganttZoomDefault is the level a page shows when it does not
      // ask for one. It is the week view the chart has always had.
      ganttZoomDefault = ganttZoomWeek
  )

  // ganttZoomLevels are the levels the chart offers, in the order they
  // are shown.
  var ganttZoomLevels = []ganttZoom{ganttZoomDay, ganttZoomWeek, ganttZoomMonth, ganttZoomQuarter, ganttZoomYear}
  ```

  `unit()` returns `"day"`, `"week"`, `"month"`, `"quarter"`, `"year"` (and `"week"` for anything else). `label()` is `unit()` with its first letter capitalised — one line, no second switch. `baseWidthRem()` returns the width of an average column at that level:

  | level | base width |
  |---|---|
  | day | 1.4rem |
  | week | 3.1rem |
  | month | 5rem |
  | quarter | 12rem |
  | year | 24rem |

  The widths are a judgement call: the total track width is the base width times the column count, so the week view keeps today's 53 × 3.1rem and the wider levels come out narrower than the card.

  `parseGanttZoom` returns the level when it is one of the five and `ganttZoomDefault` for anything else — a bad parameter must never fail the page.

- [ ] **Step 4: Implement the links**

  ```go
  // ganttZoomLink is one button of the zoom control.
  type ganttZoomLink struct {
      Level  ganttZoom
      Label  string
      Href   string
      Active bool
  }

  // ganttZoomLinks builds the zoom buttons for a page. The page's own
  // query parameters are kept, so a status filter survives a zoom
  // change.
  func ganttZoomLinks(path string, current ganttZoom, keep url.Values) []ganttZoomLink {
      links := make([]ganttZoomLink, 0, len(ganttZoomLevels))
      for _, level := range ganttZoomLevels {
          query := url.Values{}
          for key, values := range keep {
              query[key] = values
          }
          query.Set("zoom", string(level))
          links = append(links, ganttZoomLink{
              Level:  level,
              Label:  level.label(),
              Href:   path + "?" + query.Encode(),
              Active: level == current,
          })
      }
      return links
  }
  ```

- [ ] **Step 5: Run the tests to verify they pass**

  Run: `go test ./internal/web -run 'TestParseGanttZoom|TestGanttZoom' -v`
  Expected: PASS.

- [ ] **Step 6: Commit**

  ```bash
  git add internal/web/leave_gantt.go internal/web/leave_gantt_test.go
  git commit -m "feat(web): the Gantt's zoom levels — the parameter and the links"
  ```

---

### Task 2: The column builder

**Files:**
- Modify: `internal/web/leave_gantt.go` (`ganttWeek` → `ganttColumn`; `ganttHorizon`/`ganttWeeks` → `ganttBuildAxis`; `ganttCoverageBand` over a column; `buildLeaveGantt` takes the level)
- Test: `internal/web/leave_gantt_test.go`

**Interfaces:**
- Consumes: `ganttZoom` and its methods (Task 1); the existing `planningInputs`, `ganttBars`, `ganttLanes`, `ganttLeft`, `ganttWidth`.
- Produces:
  ```go
  // ganttColumn is one column of the chart: a period of the axis.
  type ganttColumn struct {
      Label     string  // the period's first day, "2026-12-14"
      Short     string  // the cell's main label
      Period    string  // the label of the period the column opens
      NewPeriod bool    // true when the column opens a new period
      Title     string  // the tooltip on the column header
      Today     bool    // true when the column covers today
      OnSite    int     // the smallest on-site headcount of the column's days
      Pending   int     // the most requests waiting on any one day of the column
      BelowFloor bool   // true when approving them would take it under the floor
      Left      float64 // the column's left edge, as a percentage of the axis
      Width     float64 // the column's width, as a percentage of the axis
      Days      int     // how many days the column covers
      start     time.Time
      end       time.Time
  }

  type ganttAxis struct {
      Start   time.Time
      Days    int
      Columns []ganttColumn
  }
  func (a ganttAxis) End() time.Time

  func ganttBuildAxis(zoom ganttZoom, from, horizonEnd time.Time) ganttAxis
  func ganttCoverageBand(inputs planningInputs, axis ganttAxis, floor int) []ganttColumn
  func ganttColumnTemplate(columns []ganttColumn) string

  func (h *Handler) buildLeaveGantt(ctx context.Context, requests []database.LeaveProposal, linkPrefix string, zoom ganttZoom) (*leaveGantt, error)
  ```

  `leaveGantt` gains `Columns []ganttColumn` (replacing `Weeks []ganttWeek`), `Zoom ganttZoom`, `Unit string`, `ZoomLevels []ganttZoomLink`, `TrackWidth string` and `ColumnTemplate string`.

- [ ] **Step 1: Write the failing test for the day level**

  ```go
  func TestGanttBuildAxis_DayLevel(t *testing.T) {
      from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
      axis := ganttBuildAxis(ganttZoomDay, from, from.AddDate(0, 12, 0))

      require.Equal(t, from, axis.Start)
      require.Len(t, axis.Columns, 366, "one column per day over the horizon")
      require.Equal(t, 1, axis.Columns[0].Days)
      require.Equal(t, "15", axis.Columns[0].Short)
      require.True(t, axis.Columns[0].Today)

      // The first of a month carries the month it opens.
      firstOfJanuary := ganttColumnOf(t, axis, "2027-01-01")
      require.True(t, firstOfJanuary.NewPeriod)
      require.Equal(t, "Jan", firstOfJanuary.Period)
  }
  ```

  `ganttColumnOf(t, axis, date)` is a test helper that returns the column covering a date — it replaces today's `ganttWeekOf` helper, which walks `gantt.Weeks`.

- [ ] **Step 2: Run the test to verify it fails**

  Run: `go test ./internal/web -run TestGanttBuildAxis -v`
  Expected: FAIL — `ganttBuildAxis` is undefined.

- [ ] **Step 3: Implement the axis and the day level**

  In `internal/web/leave_gantt.go`, replace `ganttWeek`, `ganttHorizon` and `ganttWeeks` with `ganttColumn`, `ganttAxis` and `ganttBuildAxis`.

  `ganttBuildAxis(zoom, from, horizonEnd)`:

  1. `total := int(horizonEnd.Sub(from).Hours()/24) + 1` — the number of days on the axis, `from` and `horizonEnd` inclusive.
  2. Walk the periods. The first period starts at the level's origin containing `from`: the day itself at the day level, the Monday of that week at the week level, the 1st of the month, the 1st of the quarter, the 1st of the year. Each later period starts the day after the previous period ended.
  3. A column shows `max(periodStart, from)` to `min(periodEnd, horizonEnd)`; a period entirely outside the range is skipped.
  4. `Left` = the days before the column, as a percentage of `total`; `Width` = the column's days, as a percentage of `total`.
  5. `Days` = the days shown.

  The period boundaries: the day level adds a day, the week level adds seven days, the month level jumps to the 1st of the next month, the quarter level to the 1st of the next quarter, the year level to the 1st of January. Use `time.Date` arithmetic, not `AddDate(0, 1, 0)` on the 31st (which would overflow into March).

  The labels per level:

  | level | `Short` | `Period` (shown when `NewPeriod`) | `Title` |
  |---|---|---|---|
  | day | the day of the month, `"15"` | the short month name, `"Jan"` | `"Tuesday 15 December 2026"` |
  | week | the Monday, `"14 Dec"` | the full month name, `"December"` | `"Week of Monday 14 December 2026"` |
  | month | the short month name, `"Dec"` | the year, `"2026"` | `"December 2026"` |
  | quarter | `"Q4"` | the year, `"2026"` | `"Quarter 4 of 2026"` |
  | year | the year, `"2026"` | none | `"2026"` |

  `NewPeriod` is true for the **first** column and for every column whose period differs from the previous column's period. At the day level the period is the month; at the week level it is the month of the week's Monday; at the month and quarter levels it is the year; at the year level the year is the label itself and there is no `Period`.

  The `Short` label of a clipped first column is still its period's identity — the first week column is the week of Monday 14 December even though the axis starts on the 15th.

- [ ] **Step 4: Write the failing tests for the other levels and for the proportionality**

  ```go
  func TestGanttBuildAxis_WeekLevel(t *testing.T) {
      from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC) // a Tuesday
      axis := ganttBuildAxis(ganttZoomWeek, from, from.AddDate(0, 12, 0))

      require.Equal(t, from, axis.Start, "the axis starts at today")
      require.Equal(t, 6, axis.Columns[0].Days, "the first week is clipped to today")
      require.Equal(t, "14 Dec", axis.Columns[0].Short, "the column keeps the week's identity")
      require.Equal(t, 7, axis.Columns[1].Days)
      require.Equal(t, "21 Dec", axis.Columns[1].Short)
  }

  func TestGanttBuildAxis_MonthLevel(t *testing.T) {
      from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
      axis := ganttBuildAxis(ganttZoomMonth, from, from.AddDate(0, 12, 0))

      require.Equal(t, 17, axis.Columns[0].Days, "December is clipped to today")
      require.Equal(t, "Dec", axis.Columns[0].Short)
      require.Equal(t, 31, axis.Columns[1].Days, "January is whole")
      require.True(t, axis.Columns[1].NewPeriod, "January opens a new year")
      require.Equal(t, "2027", axis.Columns[1].Period)
  }

  func TestGanttBuildAxis_ColumnsAreProportional(t *testing.T) {
      from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
      axis := ganttBuildAxis(ganttZoomMonth, from, from.AddDate(0, 12, 0))

      total := 0.0
      for _, column := range axis.Columns {
          total += column.Width
      }
      require.InDelta(t, 100.0, total, 0.01, "the columns fill the axis")

      february := ganttColumnOf(t, axis, "2027-02-15")
      march := ganttColumnOf(t, axis, "2027-03-15")
      require.Less(t, february.Width, march.Width, "a 28-day month is narrower than a 31-day one")
  }

  func TestGanttBuildAxis_QuarterAndYearLevels(t *testing.T) {
      from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
      quarter := ganttBuildAxis(ganttZoomQuarter, from, from.AddDate(0, 12, 0))
      require.Equal(t, "Q4", quarter.Columns[0].Short)
      require.Len(t, quarter.Columns, 5)

      year := ganttBuildAxis(ganttZoomYear, from, from.AddDate(0, 12, 0))
      require.Equal(t, "2026", year.Columns[0].Short)
      require.Equal(t, 17, year.Columns[0].Days, "2026 is clipped to today")
      require.Len(t, year.Columns, 2)
  }
  ```

- [ ] **Step 5: Run the tests to verify they fail, then implement the remaining levels**

  Run: `go test ./internal/web -run TestGanttBuildAxis -v`
  Expected: FAIL on the month, quarter and year assertions.

  Implement the four remaining levels in `ganttBuildAxis`, then re-run until PASS.

- [ ] **Step 6: Write the failing test for the column template**

  ```go
  func TestGanttColumnTemplate(t *testing.T) {
      from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

      days := ganttBuildAxis(ganttZoomDay, from, from.AddDate(0, 12, 0))
      require.Contains(t, ganttColumnTemplate(days.Columns), "repeat(366,", "equal columns collapse")

      months := ganttBuildAxis(ganttZoomMonth, from, from.AddDate(0, 12, 0))
      template := ganttColumnTemplate(months.Columns)
      require.NotContains(t, template, "repeat(")
      require.Equal(t, 13, len(strings.Fields(template)), "one percentage per column")
  }
  ```

- [ ] **Step 7: Implement the column template and the coverage band**

  `ganttColumnTemplate(columns)` returns the CSS `grid-template-columns` value for the header and the gridlines: when every column covers the same number of days, `repeat(N, <pct>%)`; otherwise one percentage per column, space-separated. Percentages are `days / totalDays * 100` with six decimals.

  `ganttCoverageBand(inputs, axis, floor)` replaces today's `ganttCoverageBand(inputs, from, horizonEnd, floor, weeks)`: build the per-day on-site and waiting maps over the axis's days (as today), then for each column take the smallest on-site count, the most requests waiting on any one of its days, and whether approving them would take it under the floor.

  `buildLeaveGantt` gains the `zoom ganttZoom` parameter and builds the axis with it:

  ```go
  axis := ganttBuildAxis(zoom, from, horizonEnd)
  columns := ganttCoverageBand(inputs, axis, floor)
  ```

  It also fills the new fields: `Columns`, `Zoom`, `Unit` (`zoom.unit()`), `TrackWidth` (`fmt.Sprintf("%.2f", zoom.baseWidthRem()*float64(len(columns)))`), `ColumnTemplate` (`ganttColumnTemplate(columns)`), and `From`/`To` from the axis's start and end.

  The bars move to the new axis: `ganttBars(inputs, requests, axis.Start, axis.Days)`. `ganttLeft` and `ganttWidth` are unchanged — they already work in percentages of the axis and already clamp a bar that starts before it.

- [ ] **Step 8: Update the existing tests to the new column model**

  `ganttWeekOf` becomes `ganttColumnOf` and walks `gantt.Columns`. `TestLeaveGantt_ShowsRequestsAndCoverage` keeps its assertions but looks the column up by date; the week level's first column is clipped, so the column covering `2027-03-01` is a whole week and its `OnSite`/`Pending`/`BelowFloor` are unchanged.

  Every existing call of `buildLeaveGantt` gains the level argument: `h.buildLeaveGantt(ctx, requests, "request-", ganttZoomWeek)` — the handlers' own wiring is Task 3.

- [ ] **Step 9: Run the package tests to verify they pass**

  Run: `go test ./internal/web -v`
  Expected: PASS.

- [ ] **Step 10: Commit**

  ```bash
  git add internal/web/leave_gantt.go internal/web/leave_gantt_test.go
  git commit -m "feat(web): the Gantt's columns — proportional periods at every level"
  ```

---

### Task 3: The rendering and the two pages

**Files:**
- Modify: `internal/web/templates/leave_gantt.html`, `internal/web/assets/css/matrix.css`, `internal/web/templates.go`
- Modify: `internal/web/leave_proposal_handlers.go` (`handleLeaveProposalQueue`), `internal/web/leave_requests.go` (`handleLeaveRequests`)
- Test: `internal/web/leave_gantt_test.go`

**Interfaces:**
- Consumes: `ganttColumn`, `ganttAxis`, `ganttZoomLink`, `parseGanttZoom`, `ganttZoomLinks`, the new `leaveGantt` fields (Task 1, Task 2).
- Produces: the template helper `ganttAxisStyle(trackWidth, columnTemplate string) template.CSS`.

- [ ] **Step 1: Write the failing test for the rendered page**

  ```go
  func TestLeaveGantt_RendersTheZoomControl(t *testing.T) {
      ctx := context.Background()
      db, h, cleanup := setupGuidanceHandler(t)
      defer cleanup()

      aliceID := addGuidanceMember(t, db, "Alice")
      createTestProposal(t, db, aliceID, "2027-03-01", "2027-03-02")

      req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin/leave/queue?zoom=month", nil)
      req = withUser(req, "admin@example.com", "Admin", true)
      rr := httptest.NewRecorder()
      h.handleLeaveProposalQueue(rr, req)

      require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
      body := rr.Body.String()
      require.Contains(t, body, "leave-gantt-zoom")
      require.Contains(t, body, "zoom=day")
      require.Contains(t, body, "zoom=quarter")
      require.Contains(t, body, "leave-gantt-column", "the columns are drawn")
      require.Contains(t, body, "--gantt-columns:", "the columns carry their grid template")
  }
  ```

  Check the existing test helpers first: `setupGuidanceHandler`, `addGuidanceMember`, `createTestProposal` and `withUser` already exist in the package's test files. If no admin session helper exists, use the one the other admin tests use.

- [ ] **Step 2: Run the test to verify it fails**

  Run: `go test ./internal/web -run TestLeaveGantt_RendersTheZoomControl -v`
  Expected: FAIL — no zoom control in the body.

- [ ] **Step 3: Wire the parameter into the two handlers**

  In `handleLeaveProposalQueue` and `handleLeaveRequests`:

  ```go
  zoom := parseGanttZoom(r.URL.Query().Get("zoom"))
  ```

  Pass the level to `h.buildLeaveGantt(ctx, …, zoom)`, and set the links on the chart:

  ```go
  gantt.ZoomLevels = ganttZoomLinks("/admin/leave/queue", zoom, r.URL.Query())
  gantt.ZoomLevels = ganttZoomLinks("/leave/requests", zoom, r.URL.Query())
  ```

- [ ] **Step 4: Add the template helper**

  In `internal/web/templates.go`, next to `ganttStyle`:

  ```go
  // ganttAxisStyle sets the chart's size and its column template on
  // the chart element. Both values are computed, not input, so they
  // need no escaping — but html/template rejects a style attribute
  // holding more than one declaration, so the value goes in as trusted
  // CSS.
  "ganttAxisStyle": func(trackWidth, columnTemplate string) template.CSS {
      //nolint:gosec // The values are computed, not input.
      return template.CSS(fmt.Sprintf("--gantt-track-width: %srem; --gantt-columns: %s;", trackWidth, columnTemplate))
  },
  ```

- [ ] **Step 5: Rewrite the chart's markup**

  In `internal/web/templates/leave_gantt.html`:

  - The card header gains the zoom control, after the title:

    ```html
    <div class="leave-gantt-zoom" role="group" aria-label="Chart resolution">
        {{range .ZoomLevels}}
        <a class="button is-small{{if .Active}} is-primary{{end}}" href="{{.Href}}"{{if .Active}} aria-current="page"{{end}}>{{.Label}}</a>
        {{end}}
    </div>
    ```

  - The chart element carries the size and the column template:

    ```html
    <div class="leave-gantt-inner" style="{{ganttAxisStyle .TrackWidth .ColumnTemplate}}">
    ```

  - The header's week cells become column cells, inside a `.leave-gantt-columns` grid, with the labels from the column:

    ```html
    <div class="leave-gantt-columns">
        {{range .Columns}}
        <div class="leave-gantt-column{{if .BelowFloor}} below-floor{{end}}{{if .Today}} is-today{{end}}" title="{{.Title}} — {{.OnSite}} on site{{if .Pending}}, {{.Pending}} waiting for an admin{{if .BelowFloor}}; approving them takes it under the floor of {{$.Floor}}{{end}}{{end}}">
            {{if .Period}}<span class="leave-gantt-column-period">{{.Period}}</span>{{end}}
            <span class="leave-gantt-column-label">{{.Short}}</span>
            <span class="leave-gantt-column-count">{{.OnSite}}</span>
            {{if .Pending}}<span class="leave-gantt-column-pending" title="{{.Pending}} request{{if ne .Pending 1}}s{{end}} waiting for an admin">{{.Pending}}</span>{{end}}
        </div>
        {{end}}
    </div>
    ```

  - The gridlines are one overlay of one empty element per column, placed after the head and before the lanes:

    ```html
    <div class="leave-gantt-gridlines" aria-hidden="true">{{range .Columns}}<i></i>{{end}}</div>
    ```

  - The help text names the level's unit instead of "week":

    ```
    The number under each {{.Unit}} is the smallest on-site headcount of that {{.Unit}}; the floor is {{.Floor}}.
    A red {{.Unit}} is one the requests waiting for an admin would take under the floor.
    The chart covers {{.From}} to {{.To}}. For the day-by-day view of one month, see the <a href="/leave/planning">planning board</a>.
    ```

- [ ] **Step 6: Rewrite the chart's CSS**

  In `internal/web/assets/css/matrix.css`, in the `.leave-gantt-*` section:

  - `.leave-gantt-inner` gains `position: relative` and loses `--gantt-week-width`.
  - `.leave-gantt-weeks` becomes `.leave-gantt-columns`: `display: grid; grid-template-columns: var(--gantt-columns); width: var(--gantt-track-width);`
  - `.leave-gantt-week` becomes `.leave-gantt-column` and loses `flex: 0 0 var(--gantt-week-width)` and its `border-left` — the gridlines overlay draws the column edges now.
  - `.leave-gantt-week-month` becomes `.leave-gantt-column-period`, `.leave-gantt-week-label` becomes `.leave-gantt-column-label`, `.leave-gantt-week-count` becomes `.leave-gantt-column-count`, `.leave-gantt-week-pending` becomes `.leave-gantt-column-pending`, and `.leave-gantt-week.below-floor` becomes `.leave-gantt-column.below-floor`.
  - The track's width becomes `var(--gantt-track-width)` and loses its `repeating-linear-gradient` background and its `border-left`.
  - New rules:

    ```css
    /* The vertical lines between the columns. One element per column,
       laid out on the same grid as the header, so the header's column
       edges and the lanes' lines are the same lines. */
    .leave-gantt-gridlines {
        position: absolute;
        top: 0;
        bottom: 0;
        left: 11rem;
        right: 0;
        display: grid;
        grid-template-columns: var(--gantt-columns);
        pointer-events: none;
    }

    .leave-gantt-gridlines i {
        border-left: 1px solid #eef2f7;
    }

    .leave-gantt-zoom {
        display: flex;
        gap: 0.25rem;
    }

    /* The column that covers today. */
    .leave-gantt-column.is-today {
        background: #f0f9ff;
    }
    ```

  The overlay is placed before the lanes in the DOM and the bars are positioned, so the bars paint over the lines. The member column is sticky with a white background and a `z-index` of 2, so it paints over the overlay too.

- [ ] **Step 7: Run the tests to verify they pass**

  Run: `go test ./internal/web -v`
  Expected: PASS.

- [ ] **Step 8: Look at the page**

  Run: `go build -o support-rota && ./support-rota serve --port 8080 --development`, open `/admin/leave/queue`, and step through the five levels. Check that the bars line up with the column edges, that the month view is narrower than the card, and that the day view scrolls.

- [ ] **Step 9: Commit**

  ```bash
  git add internal/web/templates/leave_gantt.html internal/web/assets/css/matrix.css \
          internal/web/templates.go internal/web/leave_proposal_handlers.go \
          internal/web/leave_requests.go internal/web/leave_gantt_test.go
  git commit -m "feat(web): the zoomable leave Gantt — five levels on the planning horizon"
  ```

---

### Task 4: The zoom survives the pages' own round-trips

**Files:**
- Modify: `internal/web/flash.go` (`SetFlash`), `internal/web/leave_proposal_handlers.go` (`handleLeaveProposalApprove`, `handleLeaveProposalDeny`)
- Modify: `internal/web/templates/leave_queue.html`, `internal/web/templates/leave_requests.html`
- Test: `internal/web/flash_test.go`, `internal/web/leave_gantt_test.go`

**Interfaces:**
- Consumes: `parseGanttZoom` (Task 1).
- Produces: `SetFlash` keeps a query already on the base path.

- [ ] **Step 1: Write the failing test for the flash**

  In `internal/web/flash_test.go`:

  ```go
  func TestSetFlash_KeepsTheBaseQuery(t *testing.T) {
      rr := httptest.NewRecorder()
      req := httptest.NewRequest(http.MethodPost, "/leave/proposals/abc/approve", nil)
      SetFlash(rr, req, "/admin/leave/queue?zoom=month", Flash{Kind: FlashKindLeaveProposalApproved})

      location := rr.Header().Get("Location")
      require.Contains(t, location, "zoom=month")
      require.Contains(t, location, "leave_proposal_approved=")
  }
  ```

- [ ] **Step 2: Run the test to verify it fails**

  Run: `go test ./internal/web -run TestSetFlash_KeepsTheBaseQuery -v`
  Expected: FAIL — the location is `/admin/leave/queue?zoom=month?leave_proposal_approved=ok`.

- [ ] **Step 3: Make `SetFlash` merge the base path's query**

  In `internal/web/flash.go`, replace the query-building block with:

  ```go
  base, rawQuery, _ := strings.Cut(basePath, "?")
  q, err := url.ParseQuery(rawQuery)
  if err != nil {
      q = url.Values{}
  }
  q.Set(string(f.Kind), kindValueFor(f))
  encodeExtras(&q, f)
  basePath = base + "?" + q.Encode()
  ```

  A base path with no query produces the same URL as before — the keys are still sorted by `url.Values.Encode()`.

- [ ] **Step 4: Write the failing test for the queue's redirect**

  In `internal/web/leave_gantt_test.go`:

  ```go
  func TestLeaveProposalApprove_KeepsTheZoom(t *testing.T) {
      // Arrange — an admin approves a request from the month view.
      ctx := context.Background()
      db, h, cleanup := setupGuidanceHandler(t)
      defer cleanup()

      aliceID := addGuidanceMember(t, db, "Alice")
      proposal := createTestProposal(t, db, aliceID, "2027-03-01", "2027-03-02")

      req := httptest.NewRequestWithContext(ctx, http.MethodPost,
          "/leave/proposals/"+proposal+"/approve", strings.NewReader("zoom=month"))
      req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
      req = withChiParam(req, proposal)
      req = withUser(req, "admin@example.com", "Admin", true)
      rr := httptest.NewRecorder()
      h.handleLeaveProposalApprove(rr, req)

      // Assert — the redirect comes back to the same resolution.
      require.Equal(t, http.StatusSeeOther, rr.Code)
      require.Contains(t, rr.Header().Get("Location"), "zoom=month")
  }
  ```

  Follow the house pattern in `internal/web/leave_proposal_decisions_test.go`: `withChiParam` puts the id in the chi route context and `withUser` puts the session in the request context. The handler does not check the CSRF token itself — the middleware does, at the router — so the test needs none.

- [ ] **Step 5: Run the test to verify it fails**

  Run: `go test ./internal/web -run TestLeaveProposalApprove_KeepsTheZoom -v`
  Expected: FAIL — the redirect has no `zoom=`.

- [ ] **Step 6: Carry the zoom through the forms and the redirects**

  - In `internal/web/templates/leave_queue.html`, both forms on each request card gain a hidden field:

    ```html
    <input type="hidden" name="zoom" value="{{$.Gantt.Zoom}}">
    ```

    Both the approve form and the deny form carry it.

  - In `handleLeaveProposalApprove` and `handleLeaveProposalDeny`, read the level and put it in the redirect path. The session is already checked before the form is read, so reading the form value here is safe:

    ```go
    zoom := parseGanttZoom(r.FormValue("zoom"))
    SetFlash(w, r, "/admin/leave/queue?zoom="+string(zoom), Flash{…})
    ```

  - In `internal/web/templates/leave_requests.html`, the status filter form gains the same hidden field, so filtering does not snap the chart back:

    ```html
    <input type="hidden" name="zoom" value="{{.Gantt.Zoom}}">
    ```

- [ ] **Step 7: Run the tests to verify they pass**

  Run: `go test ./internal/web -v`
  Expected: PASS.

- [ ] **Step 8: Commit**

  ```bash
  git add internal/web/flash.go internal/web/flash_test.go internal/web/leave_proposal_handlers.go \
          internal/web/templates/leave_queue.html internal/web/templates/leave_requests.html \
          internal/web/leave_gantt_test.go
  git commit -m "fix(web): the Gantt's zoom survives a decision and a filter"
  ```

---

### Task 5: The documentation

**Files:**
- Modify: `README.md` (the leave feature bullet), `internal/web/templates/help.html` (the leave section), `docs/LEAVE_PROPOSALS.md` (the Gantt section and the routes table), `CONSOLIDATED_REFERENCE.md` (the leave pages list)

- [ ] **Step 1: Update the README**

  In `README.md`, the leave-requests bullet says the Gantt has "one lane per team member, one column per week". Change it to name the five levels: one lane per team member, one column per day, week, month, quarter or year, chosen by the reader.

- [ ] **Step 2: Update the in-app help**

  In `internal/web/templates/help.html`, the leave section gains one paragraph after the sentence about the planning board: the chart's resolution is the reader's to pick, from a day to a year, and the choice is remembered in the link.

- [ ] **Step 3: Update the leave proposals doc**

  In `docs/LEAVE_PROPOSALS.md`:

  - The routes table: `/leave/requests` and `/admin/leave/queue` gain `?zoom=day|week|month|quarter|year` (default `week`).
  - "The leave Gantt": replace "one column per week" with the five levels, say that the window is always the whole planning horizon, and say that a column is as wide as the days it covers.

- [ ] **Step 4: Update the consolidated reference**

  In `CONSOLIDATED_REFERENCE.md`, the Leave Queue and Leave Requests entries gain a sentence: the Gantt's resolution is chosen by the reader, from a day to a year.

- [ ] **Step 5: Check every mention of the old wording**

  Run: `grep -rn "one column per week\|column per week" README.md CONSOLIDATED_REFERENCE.md docs/ internal/web/templates/`
  Expected: no hits.

- [ ] **Step 6: Commit**

  ```bash
  git add README.md internal/web/templates/help.html docs/LEAVE_PROPOSALS.md CONSOLIDATED_REFERENCE.md
  git commit -m "docs: the leave Gantt's five levels"
  ```

---

## Self-Review

**Spec coverage.** The five levels, the column origins, the proportional columns, the coverage band per column, the zoom control, the URL as the only state, the untouched guidance table and planning board, the files touched — each has a task. The spec's "the zoom is not persisted across pages (no cookie)" is Task 4's job: it *is* persisted, in the URL, across the pages' own round-trips, which is what the builder check found the spec missing.

**Gaps closed while writing this plan.** The spec left the axis origin ambiguous at the coarse levels; the builder check showed the literal reading leaves the year column 48% dead and computes "2026" from 17 days, so the axis is now pinned to today → horizon end at every level. The spec also left the zoom's survival across the approve/deny redirect unstated, which is Task 4.

**Type consistency.** `ganttZoom` → `ganttAxis` → `ganttColumn` → `leaveGantt` is one direction; `buildLeaveGantt(ctx, requests, linkPrefix, zoom)` is the only signature that changes, and both callers are updated in Task 3 (the queue) and Task 4 (the requests page's redirect is not a caller). `ganttColumnOf` replaces `ganttWeekOf` in Task 2 and is used by the tests in Tasks 2 and 3.

**Proportion.** Five tasks, each with its own test cycle. The longest is Task 2, which is the one that has to be right.
