# The leave Gantt: a working-day axis

**Date:** 2026-12-15
**Status:** design, approved in conversation ("Use A")
**Touches:** the leave Gantt's axis — `/admin/leave/queue`, `/leave/requests`

## Intent

The Gantt's day level draws a column for every calendar day, so the chart shows
Saturdays, Sundays and public holidays as if the team were working them. A Sunday
column reports the full team "on site", which is both noise and a false number — and
it disagrees with the planning board, which has skipped non-working days since it
was written.

The chart's axis becomes the sequence of **working days**: the same days the planning
board shows.

## The design

**The axis is the working days.** From today to the horizon end, the axis holds every
day the team works — weekends and public holidays are not days on the chart. A column
is a period of that axis: one working day at the day level, that week's working days
at the week level, that month's working days at the month level, and so on.

**A column is as wide as the working days it covers.** The chart's existing rule
holds, with "the days it covers" now meaning working days. At the day level that is
one day each; at the week level, five (or four, in a week with a public holiday); a
month is twenty or twenty-one.

**A bar lands on the working day it covers.** A bar's position is the number of
working days before its start, and its width is the number of working days it spans.
A leave from Friday to Monday therefore covers two adjacent columns — Friday's and
Monday's — rather than stretching across a gap; its tooltip still carries the true
dates. A leave that starts on a non-working day is drawn from the following
working day; one that ends on a non-working day is drawn to the preceding working
day.

**The coarse levels barely move.** A week column is five working days wide instead of
seven calendar days, so the weeks shift by about 0.4% of the axis — invisible. The
month, quarter and year levels shift less. The bars shift by the same hair. What
changes is that the numbers are computed over working days only, which is what they
always meant.

**The rendering does not change.** The columns are still proportional and still laid
out on one CSS grid template; only the day count behind them is different. The header
cells, the gridlines and the bars all read the same axis, so they cannot disagree.

**The caption says what the chart covers.** "The chart covers 2026-12-15 to
2027-12-15" becomes the first and last working day, and the help text says the chart
shows working days.

## The parts

| Part | Change |
|---|---|
| `ganttAxis` | Gains the working days and a map from a calendar date to the number of working days before it. `Days` counts working days, not calendar days. |
| `ganttBuildAxis` | Becomes a method on the handler (it needs `isNonBusinessDay`) and builds the axis from the working days. |
| `ganttBars` / `ganttLeft` / `ganttWidth` | Take the axis and place a bar by working days rather than calendar days. |
| `ganttCoverageBand` | Counts a column's working days instead of its calendar days. |
| The caption and the docs | Say that the chart shows working days. |

## What does not change

- The zoom levels, the column widths' proportionality, the grid template, the
  rendering.
- The planning board, the guidance table, the request flow.
- The window: every level still covers the whole planning horizon.

## Tests

- The day level emits no Saturday, Sunday or holiday column.
- A column at the week level holds that week's working days, not seven.
- A bar from Friday to Monday covers two columns, and a bar on a holiday-bearing
  week starts on the right working day.
- The coverage numbers are computed over working days.

The existing axis tests change shape: the column counts are the working-day counts
now, so the tests derive them from the fixture rather than hard-coding them.
