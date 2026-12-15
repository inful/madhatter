# The leave Gantt: a zoomable time axis

**Date:** 2026-12-15
**Status:** design, awaiting approval
**Touches:** `/admin/leave/queue`, `/leave/requests`

## Intent

The leave Gantt is the admin's overview of the team's absences across the whole planning
horizon. Today it draws one column per week, always, over the whole horizon. That is the
right default for the default horizon — but it is a single resolution, so the chart cannot
answer a question the admin actually asks: *which days exactly are thin?* (day), or *how
does the whole quarter look?* (quarter).

Zoom gives the chart a resolution axis: **day / week / month / quarter / year**, on the same
horizon, with the same data, the same floor and the same advice.

## Goals

- One chart, five resolutions, chosen by the reader.
- The window stays the planning horizon at every level. Nothing is hidden: a pending request
  is always drawn as a bar, whatever the zoom.
- The numbers in the coverage band mean the same thing at every level — *the worst moment in
  this column* — so switching resolution never changes what the chart is asserting.
- Zero new dependencies, no new client-side framework, no JavaScript required to use it.

## Non-goals

- No panning, no window offsets, no "next 30 days" navigation. The horizon is the window.
- No new environment variable for the default level. `week` is the default and stays it.
- The zoom is **not** persisted across pages (no cookie). It lives in the URL.

## Anti-goals

- **The chart must never misplace a bar.** A bar has to start and end on the day it does, at
  every level. This is the constraint that shapes the whole design (see *Proportional
  columns*).
- **The queue must never lose a request.** The list of pending requests below the chart is
  the work; the chart is the context. Zooming out may not push work out of sight.

## Constraints

- The horizon is `LEAVE_PLANNING_MONTHS` (default 12 months) — from today to
  `today + N months`.
- Leave rows for past dates are purged; the coverage band already skips days before today.
- The chart is server-rendered Go + `html/template` + Bulma, with plain CSS in
  `internal/web/assets/css/matrix.css`. There is no build step for CSS and no framework.
- The Gantt is one shared component rendered on two pages: `/admin/leave/queue` (link prefix
  `proposal-`) and `/leave/requests` (link prefix `request-`). Both get the zoom.

## Approaches considered

**A. Zoom changes the column unit; the horizon stays the window.** *(chosen)*

`?zoom=day|week|month|quarter|year`. One column per day / week / month / quarter / year over
the same horizon. Every pending request is always drawn.

**B. Zoom changes the unit *and* narrows the window** (Google Calendar style).

`day` → a fortnight, `week` → a quarter, `month` → a year, and so on, with ←/→ navigation.

B is the richer model, and it was rejected for two reasons. A request outside the window
loses its bar, so the queue would need an escape hatch ("3 requests outside this window") —
the chart and the work list stop agreeing, which is exactly what the shared
`buildLeaveGantt` data was built to prevent. And B needs navigation state: an offset, a
clamp, and the answers to "what is behind us / ahead of us" at each level. A buys the whole
day→year range for one query parameter.

**C. Snap bars to column boundaries instead of to days.** Rejected: it is the same shape as
A but lies about the data. A leave from 25 February to 5 March would be drawn as the whole
February column plus the whole March column. The chart's job is to say what approving a
request does to a day.

## The design

### The five levels

| Level | One column is | Column starts on | Column label | Base width |
|---|---|---|---|---|
| `day` | 1 day | the day itself | the day of the month (`15`); the month abbreviation on the 1st | 1.4rem |
| `week` | 7 days | Monday | `14 Dec`, with the month name when the week opens a month | 3.1rem |
| `month` | 1 calendar month | the 1st | `December`, with the year when the month opens a year | 5rem |
| `quarter` | 1 calendar quarter | Jan / Apr / Jul / Oct 1st | `Q4`, with the year when the quarter opens a year | 7rem |
| `year` | 1 calendar year | 1 January | `2026` | 16rem |

At the default 12-month horizon, starting 15 December 2026, that gives 366 day columns,
53 week columns, 13 month columns, 5 quarter columns and 2 year columns.

### The axis

**The axis runs from today to the horizon end at every level.** The first and the last column
are clipped to that range — there is no dead space, and every column's numbers are computed
over exactly the days it shows.

The reason is the coarse levels. A calendar year column that starts on 1 January would be
48% dead space at the default horizon, and "2026: 4 on site" would be a claim about a year
computed from seventeen days. Clipping the axis at today makes every column's number mean
what it says.

The columns are calendar periods, cut from that axis:

- `day` — one day each.
- `week` — one week each, starting on Monday.
- `month` — one calendar month each.
- `quarter` — one calendar quarter each.
- `year` — one calendar year each.

A clipped column keeps its period's identity: the first week column is "the week of Monday
14 December" even though the axis starts on the 15th, and the first month column is
"December" even though it shows 15–31 December.

### Proportional columns — the part that decides the implementation

A calendar month is 28–31 days, a quarter 89–92, a year 365–366. If every column were the
same width, a bar drawn to the day would not line up with the column edges: on a 960px
month view the February/March boundary would be off by ~5px, and a leave ending on
31 March would visibly stop short of the April column.

So **a column's width is proportional to the number of days it covers**, and the chart's
geometry is one continuous day axis:

- The axis is `totalDays` days wide. A column's `left` is `cumulativeDays / totalDays` and
  its `width` is `itsDays / totalDays`, both as percentages.
- The bars keep today's percentage-of-horizon arithmetic unchanged — `ganttLeft` and
  `ganttWidth` already do exactly this. They are re-pointed at the new axis origin.
- The track's total width is `baseWidth × columnCount` (e.g. 53 × 3.1rem for the week
  view, which is today's width). A column's own width is `baseWidth × days / averageDays`,
  so the average column is exactly the base width and February is (correctly) narrower than
  March.

Because every column boundary is a known percentage, the vertical gridlines in the lanes are
drawn by **one overlay of `columnCount` one-pixel lines** placed over the lanes, rather than
by today's `repeating-linear-gradient` (which assumes equal columns). The header cells
carry their own left border, at the same percentages, so the header and the lanes agree.

### What the coverage band means at each level

Unchanged in meaning, generalised in scope:

- **On site** — the *smallest* on-site headcount of the column's days. At `day` that is
  simply that day.
- **Waiting** — the *most* requests that were waiting for an admin on any one day of the
  column.
- **Below floor** — true when approving the requests waiting on some day of the column
  would take that day under the floor. Red column.

The code today computes exactly this over a week; the only change is that the range is the
column instead of the week.

### The zoom control

A button group in the Gantt's card header, right-aligned: `Day · Week · Month · Quarter ·
Year`. The current level is the primary button. Each button is a plain link to the same page
with `?zoom=<level>`; the other query parameters of the page are preserved (`?status=` on
`/leave/requests`). No JavaScript, no cookie, no server-side session state.

The URL is the only state. The links are built by the handler (it knows the path and the
other parameters), so the template stays dumb.

**The zoom survives the pages' own round-trips.** Two of them would otherwise snap the chart
back to the default: the admin's approve and deny actions on the queue redirect to the queue
afterwards, and the status filter on the requests page is a GET form. So the queue's forms
carry the level in a hidden field, the redirect carries it in the query, and `SetFlash` keeps
a query already on the path it redirects to. A reader who picks "month" keeps "month" while
they work through the queue.

### What deliberately does not change

- **The guidance table under each request card stays day-by-day.** It is the detail the
  decision is made from; the chart is the overview. Zooming the overview does not blur the
  detail.
- **The list of pending requests is never filtered.** At every level the window is the
  horizon, so every request has a bar and every card is present.
- **The planning board (`/leave/planning`) is untouched.** It is a different question — one
  month, day by day, with the team's per-day states — with its own month navigation. The
  Gantt already links to it for "the day-by-day view of one month".
- **No new environment variable.** The default level is `week`, which is today's behaviour.

### Files touched

| File | Change |
|---|---|
| `internal/web/leave_gantt.go` | `ganttWeek` → `ganttColumn`; `ganttHorizon`/`ganttWeeks` → a column builder per level; the coverage band aggregates over a column; the struct carries the zoom, the levels and their links; the axis origin and total days. |
| `internal/web/leave_proposal_handlers.go` | The queue handler reads `?zoom=` and builds the level links; the approve and deny handlers carry the level into the redirect. |
| `internal/web/leave_requests.go` | Same for the requests page, preserving `?status=`. |
| `internal/web/templates/leave_gantt.html` | The zoom button group; the header cells on the column grid; the gridline overlay; the per-level labels. |
| `internal/web/templates/leave_queue.html` | The approve and deny forms carry the level. |
| `internal/web/templates/leave_requests.html` | The status filter carries the level. |
| `internal/web/assets/css/matrix.css` | The track width, the column grid, the gridline overlay, the zoom buttons. |
| `internal/web/flash.go` | `SetFlash` keeps a query already on the redirect's base path. |
| `internal/web/leave_gantt_test.go` | Tests for the column math per level, the zoom parameter, the rendering and the redirect. |
| `README.md`, `internal/web/templates/help.html`, `docs/LEAVE_PROPOSALS.md` | The "one column per week" wording becomes the five levels. |

## What is left to the builder

1. The column builder: a `ganttZoom` type with the five levels, a `ganttColumns(zoom, from,
   horizonEnd)` that returns the origin, the total days and the columns, and the per-level
   labels and alignment.
2. The coverage band over a column instead of a week.
3. The zoom parameter: parse it, default to `week`, refuse nothing (an unknown value is the
   default, not an error).
4. The rendering: percentage-positioned header cells, the gridline overlay, the per-level
   cell width, the zoom button group.
5. The links: `?zoom=` on both pages, preserving the other parameters.
6. The tests and the documentation.
