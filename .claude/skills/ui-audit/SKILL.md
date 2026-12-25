---
name: ui-audit
description: >
  Audit the app's interface: readability, alignment, overflow, space,
  colour and behaviour, measured in a real browser at phone, tablet and
  laptop widths. Ranked findings, each with the page, the measurement
  and the smallest fix. One-shot report, changes nothing. Use for
  "audit the UI", "visual review", "check the pages look right", "is
  this readable on a phone", /ui-audit.
---

Audit the interface like the senior developer who just inherited it and
will be paged when a user cannot read it. Order of importance: readable,
aligned, nothing cut off, nothing wasted, consistent, works on a phone.
Lean still matters: a page that says too much at the wrong size is a
defect too. This is a report the user asked for, so give it in full.

The code side has its own audit (`ponytail-audit`). This is the other
half: how the app looks and how it behaves, in a browser, on real pages
with real content.

## 1. Map first

- The pages the app renders. The default list is below; add any route
  you find that is not on it, and drop any that is gone.
- The viewports: **375×780** (phone), **768×1024** (tablet), **1440×900**
  (laptop). A desktop-only audit misses half the audience.
- The theme: the **standard** one. The December theme changes the palette
  wholesale for seven days a year; say that you did not check it.
- The data each page needs to be worth looking at. An empty page shows
  empty states and says nothing about layout.

| Route | Page |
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

Rarely met, so sweep them last if there is time: `/admin/wfh/purge`,
`/admin/database/backup`, `/admin/database/restore`.

## 2. Stand it up with data

Never audit the developer's own database. Work in a directory of your
own and point the server at it.

```bash
REPO=$(git rev-parse --show-toplevel)
RUN="$PWD/.tmp/visual-audit/$(date +%Y%m%d-%H%M%S)"
mkdir -p "$RUN"
cd "$REPO" && go build -o "$RUN/madhatter" .
go run ./cmd/seed "$RUN/support_rota.db"
# The browser tool may only read files inside the workspace it is
# pointed at, and the repository is not always inside it. Copy the
# probe — it sits in scripts/ next to this file — into the run
# directory, and if the tool still refuses it, copy it into the
# directory you are working in.
cp "$REPO/.claude/skills/ui-audit/scripts/probe.js" "$RUN/probe.js"
```

The server keeps its database in its working directory, so run it from
the run directory:

```bash
cd "$RUN"
SESSION_SECRET=ui-audit-secret \
CSRF_ENABLED=false \
CHRISTMAS_THEME_ENABLED=false \
WFH_PURGE_ENABLED=false \
WFH_SETTLEMENT_INTERVAL=24h \
"$RUN/madhatter" serve 8099 --development
```

- `CHRISTMAS_THEME_ENABLED=false` — the standard theme is what is
  measured.
- `WFH_PURGE_ENABLED=false` — the purge would delete seeded history.
- `WFH_SETTLEMENT_INTERVAL=24h` — the settlement scheduler would
  otherwise change the fixture while the sweep is running.

Log in **once** and keep the session for the whole sweep:

```
navigate_page → http://localhost:8099/auth/fake/login?user=dev%40example.com&state=dev-state
```

The auth callback's rate limiter allows ten logins a minute, and a login
that is refused leaves you on the login page. If the sweep lands on
`/login`, it is the rate limiter, not a broken fixture: wait a minute
and log in again.

## 3. Look at every page, at every viewport

**If the browser tool cannot open a page, stop and say so.** Do not
report on pages you did not render. A report that claims to have
covered eighteen pages and shows none of them is worse than no
report.

For each page, at each viewport:

1. **Set the viewport.** `resize_page` will not go below about 500px, so
   the phone width needs `emulate` with `375x780x2,mobile,touch`.
2. **Navigate** to the page.
3. **Take a screenshot**, full page, to `$RUN/<page>.<width>.png`.
4. **Run the probe**: `evaluate_script` with `format: "script"` (it
   defaults to `"function"`, and the probe is a classic script, not
   a function), the probe's path as `sourcePath`,
   `$RUN/<page>.<width>.json` as `filePath`, and the page's id as
   `pageId`. The numbers land in the file; they do not come back
   into the conversation.
5. **Read the screenshot.** This is not a formality. The probe finds
   the numbers; your eyes find what no measurement can — a card that
   looks empty, a heading that shouts, two pages that style the same
   thing differently, a colour that clashes with the rest.

The probe's report is a **screen, not a verdict**:

- A contrast failure over a gradient is the worst case across that
  gradient. A short label at the light end of a gradient reads fine
  and the probe cannot tell. **Confirm every contrast failure against
  the screenshot, and drop it if the text is legible.**
- A number the probe reports but the screenshot shows to be fine is
  dropped, not argued about.

Two pages have states worth a look beyond the plain sweep, when you are
already on the page: the leave chart's zoom levels
(`?zoom=day|week|month|quarter`) lay the same data out four ways, and
on a phone the navigation collapses behind a Menu button.

## 4. Check before you report

- Every finding needs a concrete case: the page, the viewport, and what
  is wrong there. "The contrast is off" is not a finding; "the WFH
  quota's remaining figure is 2.1:1 on white, at
  `internal/web/assets/css/wfh_list.html`" is.
- Measure, do not eyeball, the things that can be measured. Quote the
  probe's number.
- A difference between two pages that should match is a finding even
  when neither is wrong on its own.
- Propose the smallest fix that works. Prefer the fix that deletes
  something.
- No style taste, no "consider", no vague worries.

## 5. Report

Very simple English: short sentences, everyday words. The reader may
never have seen this app.

Start with `What this app does:` in two or three sentences, and the
build you looked at — the commit, the date, and whether the tree was
dirty. Two audits are comparable only if they ran on the same day: the
fixture follows the server's clock, so the rota, the highlighted
column and the quota window all move with it.

Then the findings in three groups, most important first, skip empty
groups:

- **Must fix:** unreadable, cut off, or broken on a phone.
- **Should fix:** inconsistent, wasteful, or hard to read.
- **Nice to have:** small polish.

Number findings across all groups, so the user can say "fix 2 and 5". At
most 20 findings; if you left smaller ones out, say how many. The probe
reports every occurrence, so the same defect can come back dozens of
times — report it once, with the count and the class that carries it.
Every finding has all four parts, each one or two short sentences:

2. **The filter button sits a row above the field it filters** (`internal/web/templates/swaps.html:186`)
   - **What this is:** The swaps page's history filter puts the "From" date field and its "Show" button side by side.
   - **Problem:** The button lines up with the field's label rather than with the field itself, so the two do not read as one control.
   - **Fix:** Put the button in the same flex row as the input, or align the two controls to the same baseline.
   - **If we skip it:** The button looks like it belongs to the page rather than to the date beside it.

End with:

- `Verdict:` one line: what to fix first.
- `Not checked:` the pages, viewports and states you did not look at.

Nothing found: `What this app does:`, then `Healthy. Nothing to fix.` and
one line on what you checked.

One-shot report, changes no code.
