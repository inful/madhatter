# The UI audit skill — design

Date: 2026-12-24

## Intent

The eighteenth visual audit found twelve defects by driving a running MadHatter in a
browser and measuring what it rendered: contrast ratios, text sizes, horizontal
overflow. Every one of those measurements was written by hand, in a session, and thrown
away with the session. The next audit starts from nothing, and if it runs at a
different viewport or against a different fixture, its numbers are not comparable with
the last one's.

The codebase has a skill for exactly this problem on the other side of the app:
`ponytail-audit` audits a repo's code — bugs, risk, scale, missing tests, speed, bloat
— and hands back a ranked report in plain English, changing nothing. This design adds
its counterpart for the interface: a `ui-audit` skill that audits what the app looks
like and how it behaves, the same way.

## Goals

- One skill, loaded on demand, produces the same kind of report `ponytail-audit`
  produces: ranked findings, plain English, one-shot, changes no code.
- The measurements behind the findings are reproducible. Two audits of the same
  commit, at the same viewports, on the same day, produce the same numbers, so a
  finding can be checked and a fix can be confirmed.
- The skill finds what a person cannot: contrast ratios, type sizes, overflow, and
  the mismatches between two pages that should look the same.
- It does not replace looking. The screenshots are part of the audit, not an
  afterthought: the defects a measurement cannot see — balance, hierarchy, colour
  that clashes, a card that looks empty — are found by looking at them.

## Non-goals

- **Not a gate.** It does not fail the build and it is not wired into CI. Whether a
  finding is a defect or a taste is a judgement call, and the audit makes it.
- **Not a pixel-diff.** Baselines break on a live date, a rota and a birthday
  banner. Nothing here compares one run's pixels with another's.
- **Not a substitute for the written audit.** The skill produces the measurements and
  the pictures; the written findings stay a document, as `docs/INTERFACE_REVIEW.md` is.
- **Not the festive theme.** The December theme changes the palette wholesale for
  seven days a year. The skill measures the standard theme and says so.

## Constraints

- **The auth callback is rate limited** — ten tokens, ten a minute, per IP. Every
  fake login spends one, so the audit logs in once and keeps the session for the
  whole sweep.
- **The app's real database must never be touched.** The audit seeds a temporary
  directory and points the server at it.
- **Chrome may not be installed.** The skill must say so plainly and stop, rather
  than pretend to have looked.
- **A contrast number over a gradient is a screen, not a verdict.** The card headers
  carry a `linear-gradient`, so the same text can read well at one end of the
  gradient and badly at the other. Every contrast finding has to be confirmed against
  the screenshot before it is reported.

## Approaches

### 1. A skill, shaped like `ponytail-audit` — chosen

`.claude/skills/ui-audit/` in the repo: a `SKILL.md` procedure, a reference file
holding the catalogue of what to look for, and one helper script that measures.

- *For:* the deliverable is a judgement about how the app looks, and a procedure is
  the right shape for that. It matches the model the user already has for the code
  side, so the two audits read the same and an agent that knows one knows the other.
  The skill changes no code, so running it is free and reversible.
- *Against:* a skill is prose, so it only works as well as the agent following it.
  A measurement script is needed for the numbers to be comparable between runs.

### 2. A command that writes the report — considered

`go run ./cmd/visualaudit`: seeds, boots, drives Chrome, measures, writes Markdown
plus screenshots and a JSON sidecar.

- *For:* the report is generated, so it is identical every run; the numbers are
  machine-readable.
- *Against:* it produces measurements, not a judgement. The findings still need a
  person, so the tool would be half the job with all of the build cost — and the
  report it writes would be a table, not the ranked, explained report the user
  asked for.

### 3. Both — rejected for now

The skill drives the measurement script; the script is the only executable part.
There is no second entry point, and no generated report artifact to keep in sync
with what the skill finds. If the measurements turn out to be wanted on their own
later, the script is already there to wrap.

## The design

### Where it lives

```
.claude/skills/ui-audit/
    SKILL.md          the procedure
    reference.md      what to look for, in detail
    scripts/probe.js  the in-page measurement script
cmd/seed/            the fixture seeder the skill calls
```

The skill sits in the repo next to `testing-synctest`, so it is version-controlled
and shared, and so any agent working in this repo finds it. It is symlinked into
`~/.config/opencode/skills/` so it is also live in a session whose working directory
is a worktree.

### The procedure (SKILL.md)

The same four movements as `ponytail-audit`, with the interface in place of the code.

**1. Map first.** The pages the app renders and the routes that serve them; the
viewports to check (375×780 phone, 768×1024 tablet, 1440×900 laptop); the theme
(the standard one — say that the festive theme is out of scope); the data each page
needs to be worth looking at.

The default page list, every route that renders a page for a person or an admin:

| | |
|---|---|
| `/` | the dashboard |
| `/login` | the login page — it carries its own copy of the palette |
| `/help` | the user guide |
| `/leave/report` | request leave |
| `/leave/report-sick` | report today's leave |
| `/leave/impact` | the leave impact calculator |
| `/leave/manage` | my leave |
| `/leave/requests` | leave requests and the leave chart |
| `/admin/leave/queue` | the approval queue |
| `/wfh` | the WFH list and the quota card |
| `/wfh/request` | request a WFH day |
| `/wfh/swap/inbox` | the WFH swap inbox |
| `/admin/wfh` | manage WFH requests |
| `/admin/dates` | significant dates |
| `/swaps` | HAT day swaps |
| `/calendar` | the calendar |
| `/calendar/subscriptions` | calendar subscriptions |
| `/team` | team management |
| `/schedule/generate` | the schedule generator |

Two more are in the app but rarely met — `/admin/wfh/purge` and the two database
pages under `/admin/database/` — and the sweep takes them last, if it has the time.
The map step tells the agent to add any route it turns up that is not on this list.

**2. Get the app up with data.** Build it, seed a temporary database through
`cmd/seed`, serve it in development mode, log in once as the seeded administrator.

The sweep must not let the app's own background work change the fixture under it.
Two settings stop it: `WFH_PURGE_ENABLED=false`, because the purge would delete
seeded history, and `WFH_SETTLEMENT_INTERVAL=24h`, because the settlement scheduler
would otherwise materialise recurring rows and settle pending ones mid-sweep. The
server's cover reassignment runs once at boot and is idempotent, so it is left alone.

**3. Look at every page, at every viewport.** For each: take a full-page screenshot,
run `scripts/probe.js` in the page, then *read the screenshot*. The probe produces
the numbers — contrast ratios, font sizes, overflow — and the screenshot produces
the judgement. Neither alone is the audit.

**4. Report.** The same output format as `ponytail-audit`: a short "What this app
does", then the findings in three groups — **Must fix**, **Should fix**, **Nice to
have** — numbered across the groups so the user can say "fix 3 and 7". Every finding
has the same four parts: what this is, the problem, the fix, and what happens if it
is skipped. Then a one-line verdict, and a list of what was not checked.

### What to look for (reference.md)

The catalogue, one section per axis, each with the concrete case to look for and the
smallest fix that would work:

- **Readability** — measured contrast against the WCAG AA thresholds (4.5:1 for
  normal text, 3:1 for large text: 24px, or 18.66px bold); text under 12px; the
  measure of a paragraph (how many characters a line runs to); text on a gradient,
  confirmed against the screenshot.
- **Alignment** — things that should share an edge and do not; a card's contents
  against the card; the same element styled differently on two pages; a control that
  sits a row away from the thing it controls.
- **Overflow** — content past the edge of the card it belongs to; content past the
  edge of the window with nothing to scroll it; a table or chart cut through the
  middle of a cell with no cue that it scrolls.
- **Space** — a page that uses a third of the width it has; dead space between
  figures that belong together; a card that is mostly empty because its contents are
  spread to the edges.
- **Colour** — one palette or several; a colour that means one thing in one place
  and another elsewhere; a hue that clashes with the rest; state carried by colour
  alone.
- **Behaviour** — focus rings; touch targets on a phone; the navigation on a narrow
  screen; what an empty state says.

### The browser surface

The skill drives the **chrome-devtools MCP** — the browser tool the agent already has.
Its shape is what makes the probe work without the numbers passing through the
agent's context:

- `evaluate_script` takes a `sourcePath` — the probe file on disk — and a `filePath`
  to write its JSON result to. The probe's output lands in a file, not in the
  conversation.
- `take_screenshot` takes `fullPage` and a `filePath`.
- `resize_page` sets the viewport, and `emulate` sets a true device viewport
  (`375x780x2,mobile,touch`) for the phone width. `resize_page` alone cannot go
  below about 500px, so the phone sweep uses `emulate`.

### The probe (scripts/probe.js)

One script, injected by file path. It measures, and it reports **only what failed,
plus a per-page summary** — a Gantt-heavy page has thousands of text leaves, and a
sweep that returns all of them would not fit in a session.

It measures:

- **Contrast.** For every text leaf: its colour, its size and weight, the background
  composited behind it, and the ratio against the WCAG AA thresholds — 4.5:1 for
  normal text, 3:1 for large text (24px, or 18.66px bold). Only the failures come
  back.
- **Type size.** Any text under 12px, with the class that sets it.
- **Overflow.** Any element that reaches past the window with nothing to clip it, and
  any element that reaches past the card it belongs to — the two are different
  failures, and only the second one is invisible to a viewport check.
- **The measure.** How many characters a line of prose runs to, measured with a
  canvas. Over about 90 is a line the eye loses.
- **Targets.** Interactive elements under 24×24 on a phone.

The per-page summary carries the counts, the worst contrast on the page and the
smallest type on it, so a page that is clean says so in one line.

The script is a *screen*, not a verdict, and the skill says so in as many words. A
gradient background has no single answer for "what is behind this text": the card
header's gradient is light at one end and dark at the other, so a short label at its
light end is reported as a failure although it reads perfectly. So:

- a contrast failure is reported only after it has been confirmed in the screenshot;
- a number the probe produced that the screenshot shows to be legible is dropped,
  not argued about.

There is no second measurement pass and no pixel analysis. The eighteenth audit's
first pass produced exactly this false positive — a birthday banner measured at 2.9:1
that reads at 5.0:1 — and an agent looking at the picture settles it in a second.
Keeping the pass single keeps the skill honest about what it is: a screen plus a pair
of eyes.

What the probe cannot see at all — balance, hierarchy, a colour that clashes, a card
that looks empty — is in `reference.md`, to be found by looking.

### The fixture (cmd/seed)

The audit needs pages with something on them; an empty database shows empty states
and says nothing about layout. `cmd/seed` is a separate `package main` under
`cmd/seed/` — a development tool beside the app, like `scripts/gen_favicon.py`, not
a subcommand of the product's CLI (a "seed this database" command in the shipped
binary is a footgun, and it would drag the README and the consolidated reference
along with it). It takes a database path and writes:

- ten team members, some with recurring WFH days;
- leave proposals in every state the schema allows — `proposed` (waiting for a
  decision), `approved`, `denied`, `cancelled` — so the requests table, the approval
  queue and the leave chart all have rows;
- WFH rows in `approved` and `withdrawn`, recurring and ad-hoc, so the quota card has
  figures and the on-site picker has a date to pick;
- a swap request in `pending`;
- a rota for the next fourteen days, so the schedule matrix is full.

The dates are relative to the server's today, so the fixture always straddles the
current day: today is on the matrix, this week's leave is in the request list, and
the picker's dates are in the future. There is no date override — the app's own
"today" is the server clock, so pinning the seed without pinning the app would give
a world that never existed. It writes through `internal/database`, the same path the
e2e suite's seeding helper uses.

### Comparable, and where the pictures go

Two runs are comparable when they run on the same day: the fixture is anchored to the
server's today, so the rota, the highlighted column and the quota window all follow
the clock. Across days the app's own content differs — that is the app behaving
correctly, not the audit drifting — so the report carries the run date, and the
skill says which day it audited. It also records the commit and whether the tree was
dirty: "which build did this audit look at" is the first question anyone asks when a
finding turns out to be already fixed.

The pictures and the probe's JSON land in `.tmp/visual-audit/<run>/`, the
repository's gitignored scratch bucket for local QA output. Nothing is written into
`docs/`, and the skill changes no code — the report is the conversation, as
`ponytail-audit`'s is.

### Who runs it, and in what state

The sweep runs as the seeded administrator, who sees every page in the list. A plain
member's view is not swept; the skill says so in what it did not check.

Two pages have states worth a look beyond the plain sweep: the leave chart's zoom
levels (`?zoom=day|week|month|quarter`) lay the same data out four different ways,
and on a phone the navigation collapses behind a Menu button. The sweep covers the
plain page at each viewport; the agent checks those alternate states when it is
already on the page.

### What it does not decide

The skill does not report "this looks bad" as a finding without a case. A finding
needs the page, the viewport and the measurement — or, for something only the eye can
see, the page, the viewport and what is wrong with it in words someone else could
check. And it proposes the smallest fix that works, the way `ponytail-audit` does.

## The parts of the how I decided

- The skill is in the repo (`.claude/skills/ui-audit/`), not in the global config
  alone, so it is shared and version-controlled. `AGENTS.md` points at it, the way
  it points at `testing-synctest`, so an agent working in this repo finds it whether
  or not the skill is loaded.
- The skill must not depend on being loaded to be usable: it resolves its own files
  through the repository root (`git rev-parse --show-toplevel`), not relative to the
  skill directory, because the global copy is a symlink to the repo copy and a
  relative path would break the moment it is read through the link.
- Loading it in this user's opencode is a machine-local step — a symlink from
  `~/.config/opencode/skills/ui-audit` to the repository's copy. The repository does
  not depend on it; the symlink only makes the skill appear in the list of loadable
  skills.
- The report is delivered in the conversation, like `ponytail-audit`'s, and the
  screenshots are written to the run's scratch directory so the findings can be
  checked against them. Nothing is written into `docs/`.
- The seeder is a separate program under `cmd/seed/`, not part of the skill, because
  the Go tool ignores dot-directories and the skill lives in one.
- The probe ships as a file the agent injects by path, rather than being pasted into
  `SKILL.md` — it is too long to read inline, it can be edited without touching the
  prose, and the browser tool can return its JSON straight to a file so the numbers
  never have to pass through the conversation.

## Left to the builder

- The exact wording of the skill.
- Whether `reference.md` is one file or split per axis.
- Whether the probe returns its findings as a JSON blob or as a rendered table.
