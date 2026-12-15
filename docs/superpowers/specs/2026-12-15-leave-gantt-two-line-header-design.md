# The leave Gantt: a two-line header, and no year view

**Date:** 2026-12-15
**Status:** design, approved and shipped
**Touches:** the leave Gantt's header on `/admin/leave/queue` and `/leave/requests`

## Intent

The chart's header is one row of column labels. A reader looking at the day
view sees bare day numbers with no sense of which week they are in; a reader
looking at the week view sees bare dates with no sense of the month. The
labels carry no way to move between resolutions, either — only the button
group in the card header does that, away from the data.

The header gains a second line: the period above, above the column it covers.
Both lines are links wherever there is a level to go to, so the chart itself is the navigation.

The year view is dropped: at the default 12-month horizon it is two columns
that say nothing a quarter does not.

## The levels

`day`, `week`, `month`, `quarter`. The buttons become Day / Week / Month /
Quarter. `?zoom=year` — and any other unrecognised value — falls back to the
week view, exactly as an unknown value does today, so an old bookmark still
renders.

## The header

Two rows, stacked, over the member lanes:

```
│      W51       │      W52       │  ← row 1: the period above
│ 15 │ 16 │ 17 │ 18 │ 21 │ 22 │ 23 │  ← row 2: the columns
```

**Row 1 holds the period above the column, row 2 the column's own label.** A
cell in row 1 spans the columns it covers; a cell in row 2 is one column.

| View | Row 1 | Row 1 goes to | Row 2 | Row 2 goes to |
|---|---|---|---|---|
| day | the ISO week, `W51` | the week view | the day of the month, `15` | nothing below — plain text |
| week | the month name, `December` | the month view | the ISO week, `W51` | the day view |
| month | the quarter, `Q4` | the quarter view | the month, `Dec` | the week view |
| quarter | the year, `2026` | nothing above — plain text | the quarter, `Q4` | the month view |

So row 1 goes **up** one level and row 2 goes **down** one level, and at the
two ends the label that has nowhere to go is plain text rather than a dead
link.

The on-site and pending counts stay in row 2, under the column's label, with
the tooltips they have today. Row 1's cells carry the period's name and say
where the link goes.

## Keeping the reader's place

The window is always the whole planning horizon, so a level switch on its own
re-opens the chart scrolled to the left. Every link therefore carries a
fragment to the period it names:

```
?zoom=week#gantt-week-2026-12-14
```

Every cell — in either row — carries `id="gantt-<level>-<the period's first
day>"`: `gantt-week-2026-12-14`, `gantt-quarter-2026-10-01`,
`gantt-year-2026-01-01`. The level is in the id because a period cell and a
column cell can start on the same day — the Q4 cell and the October column
both start on 1 October — and ids must be unique on a page. A page's two rows
hold two different levels, so no two cells share an id, while the same period
has the same id at every zoom. The browser scrolls the chart to the fragment's
cell. The cells get `scroll-margin-left` equal to the member column's width,
so the target lands beside the sticky member column rather than under it.

A link **up** (row 1) carries the cell's own anchor: the week in the day
view's row 1 and the week's column in the week view's row 2 are both
`gantt-week-2026-12-14`, and the coarser view always has a column for the
period. A link **down** (row 2) does not: the finer view may have no cell with
this column's anchor — when the horizon ends in the first days of a month, the
last month's column exists, but the cut-off week at the end starts in the
previous month, so the week view has no `gantt-month-…` cell for it. The link
carries the anchor of the finer view's **column** that holds this column's
first working day, which always exists. The row-1 ids stay on the page as
deep-link targets for a reader's own bookmark.

## The geometry

Nothing about the axis changes. Row 2 is the column grid that exists today —
one CSS template, `--gantt-columns`. Row 1 is still a grid of its own, but it
uses the same `--gantt-columns` template, so the two grids have identical
tracks; a period cell is placed on it with
`grid-column: <first column> / span <how many columns>`, so a cell covers
exactly its columns. (An earlier draft gave row 1 its own `--gantt-periods`
template, with percentages summed over the columns a period covers; the two
grids drifted apart by sub-pixel rounding, so row 1 now reuses the column
template.)

The gridline overlay draws one line per column. It spans the whole chart, so
it would cross row 1; row 1 therefore gets an opaque background and a
`z-index` above the overlay, and draws its own boundaries at the period edges.

## What does not change

- The axis, the columns' proportionality, the bars, the coverage numbers.
- The zoom buttons: they stay, with one fewer.
- The planning board, the guidance table, the request flow.

## What goes

- The year level: its constant, its labels, its column-width, its tests.
- `?zoom=year` stops being a level and becomes an unknown value.

## Tests

- The header renders two rows at every level, and the row-1 labels are what
  the table above says for that level.
- A row-1 link points at the level above and carries the fragment of the
  period it names; a row-2 link points at the level below.
- At the day level the row-2 labels are plain text, and at the quarter level
  the row-1 labels are.
- The ISO week number: 14 December 2026 is `W51`, 28 December 2026 is `W53`,
  and 4 January 2027 is `W01` — the ISO year rolls while the calendar year
  has not.
- `?zoom=year` renders the week view, not an error.
- The period grid tiles the axis: the periods' widths sum to 100% and a
  period's cell starts where its first column does.
