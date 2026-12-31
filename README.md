# Support Rota System

A comprehensive support duty management system with automatic scheduling, leave management, calendar subscriptions, and OAuth2 authentication.

## Features

### Core Functionality
- **Round-robin scheduling**: Fair-distribution assignment; weekends and holidays skipped.
- **Leave management**: Unified `LeaveTypeLeave` / `LeaveTypeConference` tagging. Same-day leave via `/leave/report-sick` (any authenticated user; date pinned to today; duplicates refused). Conference leave is web-only.
- **Leave requests with admin approval** ([`docs/LEAVE_PROPOSALS.md`](docs/LEAVE_PROPOSALS.md)): Employees file leave requests for dates up to `LEAVE_PLANNING_MONTHS` ahead (default 12 months); a request may not run for longer than a year, because the engine assigns a cover for every working day of it; an admin approves or declines each one in `/admin/leave/queue`, with the on-site headcount of every requested day shown as advisory guidance; a request whose range the rules refuse cannot be approved at all — the Approve button is off and the card says why. Every request — waiting for a decision, approved, declined or withdrawn — is listed at once on `/leave/requests` (the last year of it; older decided requests are pruned, the way the absence they produced is), with a Gantt chart over the planning horizon: one lane per team member, one column per day, week, month or quarter on the days the team works, chosen by the reader; a two-line header whose top line names the period above each column and whose labels link to another level where there is one, changing the resolution and keeping the reader's place; the on-site headcount in each column's header and the requests as bars to click. Approving a request creates the leave and assigns its covers; if the request would leave the team below the on-site floor, the conflicting WFH days are withdrawn automatically — except the WFH days of a member who never comes on site, which are never withdrawn: they are not in the office to begin with, so their day frees no seat.
- **Assigned WFH (seat cap)**: System-allocated WFH rows when on-site headcount would exceed `WFH_SEAT_CAP`. See [`docs/ASSIGNED_WFH.md`](docs/ASSIGNED_WFH.md) for the picker logic, exempt flag, swap mechanic, and dashboard ass/chair ratio.
- **Automatic cover assignment**: Covers assigned automatically when a team member goes on leave, using an independent R2 rotation for fairness.
- **Significant dates** ([`docs/SIGNIFICANT_DATES.md`](docs/SIGNIFICANT_DATES.md)): The workplace dates people must not miss — the deadline for proposing leave for a given period, the day the office closes for maintenance. An admin adds, edits and removes them at runtime on `/admin/dates`, with no release and no redeploy. A date becomes visible a configurable number of days before it falls due (default 7, `SIGNIFICANT_DATES_AHEAD_DAYS`) and disappears once it has passed; a yearly date comes back on the same day every year without being entered again. The dates that are due soon show on the dashboard, on the leave-request form, on the leave requests list, and in the calendar feed.
- **Calendar subscriptions**: Personal ICS feeds per member with HAT, leave, approved WFH, holiday, and birthday VEVENTs (the last with `RRULE:FREQ=YEARLY`). Templated descriptions are overridable per event kind — see [Calendar template overrides](#calendar-template-overrides) below. HAT days covered by a swap suppress the per-member feed; the cover renders with `(COVER)`. Birthdays surface on every subscriber's feed; gate with `CALENDAR_BIRTHDAYS_ENABLED=false`.
- **Holiday support**: Holidays fetched from iCal URLs (`HOLIDAY_URLS`); scheduling skips them automatically. A holiday that carries a time of day is dated on the UTC day it falls on — the app's day is the UTC day, and the rota schedules on UTC dates.
- **Weekend/holiday awareness on the dashboard**: Status card header reads "Weekend" or "Holiday: <name>" with an Off tag; WFH override buttons hide with a "Next business day" note; schedule matrix shows "No support today" with the next business day.
- **No-one-WFH day marker**: When today has zero WFH rows and at least one person at work, an informational "No one is WFH today" banner appears with an 🏢 "All in" chip in the matrix column header. Mutually exclusive with the full-team banner (gold wins).
- **Birthday celebrations** ([issue #60](https://github.com/inful/madhatter/issues/60)): Optional birthdates trigger a 🎂 banner (any active birthday in the next 7 days) and a one-time confetti blast (exact day). Year is stored but never reaches the calendar. Gated by `BIRTHDAY_CONFETTI_ENABLED`, respects `prefers-reduced-motion: reduce`.
- **Fun effects on the dashboard** ([issue #59](https://github.com/inful/madhatter/issues/59)): Confetti burst when the full team is on-site, December snow, autumnal-equinox falling leaves, New Year's Eve fireworks on 31 December, and a marker for each of the year's other turning points — rising green at the vernal equinox (20 March), rising sun at the summer solstice (21 June), a snowflake flurry at the winter solstice (21 December). Each has its own operator gate (`CONFETTI_ENABLED`, `SNOW_ENABLED`, `LEAVES_ENABLED`, `FIREWORKS_ENABLED`, `VERNAL_EQUINOX_ENABLED`, `SUMMER_SOLSTICE_ENABLED`, `WINTER_SOLSTICE_ENABLED`). All respect `prefers-reduced-motion: reduce`.
- **Christmas theme**: From 18 to 24 December MadHatter dresses up — every page (dashboard, team, leave, swaps, WFH, calendar, login) turns green and cranberry, gold accents the card rims and buttons, snow falls across the screen, the top hat becomes a Santa hat, and a "Merry Christmas" banner greets you on every page. The window is calendar-driven, so it switches itself off on the 25th. Gated by `CHRISTMAS_THEME_ENABLED`; respects `prefers-reduced-motion: reduce`.
- **Error reporting**: Panics, 5xx responses and server errors are reported to a Sentry-compatible tracker (Sentry or a self-hosted Rustrak) with the request that failed and the internal cause. The background workers' failures and panics are reported too. Off unless `SENTRY_DSN` is set. See [Error reporting](#error-reporting).

### User Interface
- **Web dashboard**: HTMX-based responsive server-side-rendered UI (no SPA framework).
- **Navigation bar**: Every page carries a bar with the pages a reader comes back for — dashboard, my leave, requests, swaps, WFH, calendar, help — and, for an admin, an **Admin** section behind one button. The page you are on is marked with `aria-current="page"`. On a narrow screen the bar collapses into a popover behind a Menu button; the admin pages open in place.
- **Onboarding card**: While a team has recorded nothing yet — no leave request, no WFH day, no rota history — the dashboard shows a "Get started" card with the three first steps and a link to each: add the team members (admins only), request the first leave, and subscribe to the calendar. It disappears once the team has got going.
- **Team page as a list**: A name filter over the rota-member and login-account lists, and each member's settings (recurring WFH days, exemption from the seat-cap picker) behind a disclosure, so a dozen members are a dozen rows rather than a dozen forms.
- **One vocabulary for the states**: The pages name the same states the same way — **On-site**, **WFH**, **Away**, **Conference**, and, for a request, **Waiting for a decision** / **Approved** / **Declined** / **Withdrawn**.
- **REST API**: HUMA-based, with auto-generated OpenAPI at `GET /openapi.json` (the interactive page at `GET /docs` is served in development mode only).
- **CLI tools**: Kong-based command-line interface for all operations.

### Authentication & Security
- **OAuth2 authentication**: Forgejo and GitLab providers, configured via per-provider env vars (`FORGEJO_*`, `GITLAB_*`).
- **Group-based access control**: Optional GitLab group/subgroup restriction via `GITLAB_ALLOWED_GROUP`.
- **Session management**: Secure token hashing (SHA-256) and encryption (AES-256-GCM).
- **Role-based access**: Admin and Regular. The **first user to sign in becomes admin automatically**; subsequent users land in a pending state and need admin approval from `/team/users` before they can sign in. Admins can promote, deactivate, or reactivate accounts. Deactivating an account ends the session, stops the API tokens and stops the member's calendar feed — the feed URL is public and the token in its path is the only thing that authenticates it, so a deactivated member must not keep one.
- **Development mode**: Fake OAuth provider (`serve --development`) for local testing.
- **Per-IP rate limiting**: Token-bucket limiter on `/auth/login/{provider}` (10 req/min) and `/api/v1/tokens/*` (30 req/min). Returns `429` with `Retry-After`. Bucket sizes are hardcoded today — env-var overrides are planned but not wired.
- **Defensive HTTP response headers**: `Content-Security-Policy: default-src 'self'`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: same-origin`; HTTPS adds `Strict-Transport-Security: max-age=63072000; includeSubDomains`. Third-party CSS/JS/fonts are vendored under `internal/web/assets/` so the strict CSP stays tight.

### Advanced Features
- **Automatic schedule maintenance**: 14-day rolling schedule; fills gaps but preserves existing assignments ("static as possible"). Triggers on team changes, leave reports, and page loads.
- **Static scheduling**: Existing assignments are preserved; only gaps are filled.
- **Event-driven updates**: Schedule maintenance runs on team changes, leave reports, and web requests — no manual cron.
- **Dual-mode generation**: The web form on `/schedule/generate` offers `fill gaps` (default) and `regenerate from scratch` (the `regenerate` checkbox). The CLI's `schedule generate` always fills gaps — it has no mode flag.
- **Presence tracking**: Dashboard visual indicators for who's available, on leave, or WFH.
- **Work From Home (WFH)**: Ad-hoc requests plus contractual recurring weekdays. The settlement scheduler auto-approves or denies pending requests within a configurable window ahead. Same-day WFH via the dashboard button, `POST /api/v1/wfh/report-today`, or `wfh report <member-id>` CLI. The seat-cap picker, swap mechanic, quota rules, and withdrawal semantics are in [`docs/ASSIGNED_WFH.md`](docs/ASSIGNED_WFH.md); env vars are in [Configuration → Work From Home (WFH)](#work-from-home-wfh); the full design rationale is in [`plans/assigned-wfh-plan.md`](plans/assigned-wfh-plan.md).
- **Email notifications**: Team members are emailed on HAT-swap requests, WFH state changes, and cover assignments. One-click unsubscribe via HMAC-signed token in every email (RFC 8058 `List-Unsubscribe` headers). See [`docs/NOTIFICATIONS.md`](docs/NOTIFICATIONS.md).

## Quick Start

### Prerequisites
- Go 1.26 or later
- SQLite3 (included via github.com/ncruces/go-sqlite3)

### Installation
```bash
# Clone or download the project
cd madhatter

# Build the application. The ldflags inject the build identity
# into the running binary so the version reported in the footer
# of every page matches what goreleaser / your release pipeline
# shipped. Without ldflags the binary prints "dev" in the footer.
go build -ldflags "\
  -X github.com/inful/madhatter/internal/version.Version=v0.46.0 \
  -X github.com/inful/madhatter/internal/version.Commit=$(git rev-parse --short HEAD) \
  -X github.com/inful/madhatter/internal/version.BuildTime=$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  -o support-rota

# Run tests
go test ./...
```

The footer at the bottom of every page renders `{{version}}` as
`v0.46.0` (or `v0.46.0+abc1234` when a Commit is set), so users can
see at a glance which build they are looking at when filing a bug.
GoReleaser is already wired in `.goreleaser.yaml` to inject these
on tag builds.

### Basic Usage

#### 1. Add Team Members
```bash
./support-rota team add "Alice Johnson" alice@example.com
./support-rota team add "Bob Smith" bob@example.com
./support-rota team add "Charlie Brown" charlie@example.com
```

#### 2. Start Web Server
```bash
# Production mode (requires OAuth configuration)
./support-rota serve 8080

# Development mode (no OAuth setup required)
./support-rota serve 8080 --development
```

#### 3. Access the Interface
- Navigate to `http://localhost:8080`
- The system automatically maintains a 14-day rolling schedule
- First user to login becomes admin automatically

#### 4. Report Leave
```bash
# Via Web Interface
# Navigate to /leave/report (requires login)
```

A request filed here waits for an admin to approve it — see
[leave requests](#leave-requests). For conference leave, use the same
form. The end date is inclusive.

#### 5. Create Calendar Subscription
```bash
# Via CLI
./support-rota calendar subscribe alice@example.com

# Via Web Interface
# Navigate to /calendar (requires login)
```

## Architecture Overview

### Technology Stack
- **Language**: Go 1.26
- **API Framework**: HUMA v2 with go-chi/chi router
- **Web Framework**: HTMX (server-side rendering)
- **Database**: SQLite (github.com/ncruces/go-sqlite3)
- **CLI Framework**: Kong
- **Authentication**: OAuth2 (Forgejo, GitLab)
- **Calendar Format**: ICS (iCalendar)

### Database Schema
```
team_members          - Team member records
leave_records         - Leave requests and status
rota_assignments      - Daily support assignments
calendar_subscriptions - User calendar subscriptions
users                 - OAuth user accounts
sessions              - User sessions (hashed tokens)
```

### Key Components

#### Schedule Engine (`internal/rota/engine.go`)
- Round-robin assignment algorithm
- Weekend and holiday skipping
- Cover assignment logic
- Independent R2 cover rotation for fairness

#### Schedule Maintenance (`internal/rota/maintenance.go`)
- `EnsureSchedule()` - Creates 14-day rolling schedule
- `GenerateMissingDays()` - Fills gaps while preserving assignments
- `RegenerateSchedule()` - Recreates schedule from scratch
- `HandleTeamChange()` - Updates schedule on team changes
- `HandleLeaveChange()` - Creates cover assignments

#### Holiday Service (`internal/holiday/`)
- Automatic fetching from iCal URLs
- Background scheduler (daily updates)
- Integration with schedule engine
- API endpoints for status and refresh

#### Authentication System (`internal/auth/`)
- OAuth2 provider abstraction
- Session management with SHA-256 hashing
- Token encryption with AES-256-GCM
- Role-based middleware

## Configuration

### Environment Variables

The application is primarily configured through environment variables.

#### Production-critical

| Variable | Default | Notes |
| --- | --- | --- |
| `SESSION_SECRET` | none | Required in production. It is the HMAC key for the one-click unsubscribe links — it does **not** sign or validate sessions (those use a random token stored hashed). Rotating it invalidates outstanding unsubscribe links, not logins. |
| `TRUSTED_PROXY_CIDRS` | _unset: loopback and private peers are trusted_ | The proxies whose `X-Forwarded-For` / `Forwarded` headers may be read. The rate limiter keys on the client the proxy reports, and the header is a claim — a client that reaches the app directly would otherwise choose its own bucket. Name the proxies (e.g. `172.20.0.0/16`) to stop the guessing; unset means a peer on the loopback or a private network is a proxy and a public peer is a client. A forwarded **host** is read only when the request came from a trusted proxy — the subscription URLs carry the member's feed token, and the host decides where that token goes. A header is not proof: a client that reaches the app directly can send `X-Forwarded-For` itself, so the peer is what counts. |
| `CSRF_ENABLED` | `true` | Turns the CSRF check on every state-changing form off. **Leave it on in production.** It exists for the browser test harness and for local flows that POST without a cookie jar; a deployment that sets it to `false` lets any site the member visits submit a form as them. |

#### OAuth provider configuration

At least one provider must be configured for production authentication.

With no provider configured the server still starts — the read-only pages stay reachable — but the rota is not published: the dashboard answers `503` until an OAuth provider is set up, so the team names, the rota and the birthdays never reach an anonymous visitor.

| Variable | Default | Notes |
| --- | --- | --- |
| `FORGEJO_CLIENT_ID` | none | Enables Forgejo auth when set. |
| `FORGEJO_CLIENT_SECRET` | none | Forgejo OAuth client secret. |
| `FORGEJO_REDIRECT_URL` | none | Forgejo callback URL. |
| `FORGEJO_AUTH_URL` | `/login/oauth/authorize` | Override for self-hosted Forgejo. |
| `FORGEJO_TOKEN_URL` | `/login/oauth/access_token` | Override for self-hosted Forgejo. |
| `FORGEJO_USERINFO_URL` | `/api/v1/user` | Override for self-hosted Forgejo. |
| `FORGEJO_SCOPE` | `read:user` | Forgejo OAuth scope. |
| `GITLAB_CLIENT_ID` | none | Enables GitLab auth when set. |
| `GITLAB_CLIENT_SECRET` | none | GitLab OAuth client secret. |
| `GITLAB_REDIRECT_URL` | none | GitLab callback URL. |
| `GITLAB_AUTH_URL` | `https://gitlab.com/oauth/authorize` | Override for self-hosted GitLab. |
| `GITLAB_TOKEN_URL` | `https://gitlab.com/oauth/token` | Override for self-hosted GitLab. |
| `GITLAB_USERINFO_URL` | `https://gitlab.com/api/v4/user` | Override for self-hosted GitLab. |
| `GITLAB_SCOPE` | `read_user` | If `GITLAB_ALLOWED_GROUP` is set and `GITLAB_SCOPE` is unset, the effective default becomes `read_api read_user`. |
| `GITLAB_ALLOWED_GROUP` | none | Optional GitLab group/subgroup path restriction, for example `myorg/platform`. |

#### Work From Home (WFH)

| Variable | Default | Notes |
| --- | --- | --- |
| `WFH_ENABLED` | `true` | Enables the WFH feature. |
| `WFH_MIN_ONSITE_PERCENTAGE` | `50.0` | Percentage of active team members that must be on-site; rounded up before comparison with the absolute floor. |
| `WFH_MIN_ONSITE_ABSOLUTE` | `1` | Hard floor for the on-site minimum; the system uses whichever of this and the rounded-up percentage is higher. |
| `WFH_MAX_DAYS_PER_PERIOD` | `2` | Max WFH days per quota period, counting pending and approved requests and contractual recurring weekdays. |
| `WFH_PERIOD_DAYS` | `7` | Length of one WFH quota period. Must be greater than zero: a period of zero is refused at startup, and the WFH feature stays off with the reason in the log. |
| `WFH_PERIOD_ANCHOR` | `2026-01-05` | Reference date used to compute WFH periods. Must use `YYYY-MM-DD`. |
| `WFH_SETTLEMENT_DAYS` | `7` | Number of days ahead that pending WFH requests are auto-settled. The default matches `WFH_PERIOD_DAYS` so a request submitted any time in the current period is settled by the next scheduler tick. |
| `WFH_REQUEST_HORIZON_DAYS` | `90` | Maximum number of days ahead a WFH request can be submitted. Requests beyond this horizon are rejected with a 422 in the API and a banner in the web form. |
| `WFH_PURGE_ENABLED` | `true` | When `true`, the daily scheduler hard-deletes `wfh_requests` rows whose date is strictly before the start of the previous quota period. The current and previous periods are always preserved. Opt out with `WFH_PURGE_ENABLED=false`. The same cutoff is exposed via `wfh purge [--apply]` and `/admin/wfh/purge`; both default to dry-run. |
| `WFH_SETTLEMENT_INTERVAL` | `15m` | Period between settlement scheduler ticks (Go duration format, e.g. `5m`, `1h`, `30s`). Lower values reduce the perceived latency between a request submission and the approve/deny decision; higher values save on CPU. |
| `WFH_SEAT_CAP` | _unset_ | Hard seat cap on the office. When set, the settlement scheduler inserts system-allocated **Assigned** WFH rows for any day where the on-site headcount would exceed the cap. Picks prefer members with the fewest voluntary WFHs in the period, then a co-presence tiebreaker, then alphabetical. See [`docs/ASSIGNED_WFH.md`](docs/ASSIGNED_WFH.md) for the full reference. |
| `WFH_ASSIGNMENT_ENABLED` | `true` | Master switch for the seat-cap picker. Setting this to `false` leaves the cap in the dashboard math but disables the picker so no `Assigned` rows are written. |
| `WFH_COPRESENCE_ENABLED` | `true` | Master switch for the co-presence tiebreaker. When `false`, the picker falls back to "fewest voluntary WFHs in the period, then alphabetical". |
| `WFH_COPRESENCE_HORIZON_DAYS` | `14` | Calendar days the co-presence scanner looks back when scoring members for a pick. |
| `WFH_COPRESENCE_RETENTION_DAYS` | `30` | How long the co-presence history rows are kept in `wfh_co_presence` before they're pruned. |

#### Dashboard

| Variable | Default | Notes |
| --- | --- | --- |
| `HAT_LINK_URL` | none | URL the HAT day badge in the dashboard Today card links to (opens in a new window via `target="_blank" rel="noopener"`). When unset, the badge renders as a plain `<span>` (the original behavior). Useful for an on-call runbook, a Slack channel, or a PagerDuty rotation page. |
| `CONFETTI_ENABLED` | `true` | Enables the celebratory confetti burst on the dashboard when the entire team is on-site on a business day. The burst uses the vendored [canvas-confetti](https://github.com/catdad/canvas-confetti) library and respects `prefers-reduced-motion`. |
| `SNOW_ENABLED` | `true` | Enables a gently-falling snow storm on the dashboard throughout December. Uses the vendored canvas-confetti library; snow short-circuits entirely when `prefers-reduced-motion: reduce` is set. |
| `LEAVES_ENABLED` | `true` | Enables a storm of falling leaf emojis (🌿 herb, 🍁 maple, 🍂 fallen, 🍃 wind-fluttering) on the dashboard on the autumnal equinox (September 23) when the entire team is on-site on a business day. Uses `confetti.shapeFromText` to rasterise the emojis into particle sprites; respects `prefers-reduced-motion`. |
| `BIRTHDAY_CONFETTI_ENABLED` | `true` | Enables the birthday confetti blast on the dashboard when a member has a birthday today (issue #60 follow-up). The blast fires from the top corners with pink + gold particles interleaved with 🎂 cake and 💗 heart shapes. Distinct from the full-team confetti burst (different origin, smaller particle count, distinct shape set); both can fire on the same day. Respects `prefers-reduced-motion: reduce`. |
| `FIREWORKS_ENABLED` | `true` | Enables a fireworks show on the dashboard on New Year's Eve (31 December): a burst every 400 ms for 8 seconds, in gold, red, green, blue and white. Uses the vendored canvas-confetti library; the show short-circuits entirely when `prefers-reduced-motion: reduce` is set. |
| `VERNAL_EQUINOX_ENABLED` | `true` | Enables the vernal equinox marker on the dashboard on 20 March: green shoots and a blossom (🌷 🌱 🌿) rise from the bottom of the page, in greens and a blossom pink. Calendar-only — it fires whoever is in, unlike the autumnal equinox, which waits for the whole team. Uses the vendored canvas-confetti library; the storm short-circuits entirely when `prefers-reduced-motion: reduce` is set. |
| `SUMMER_SOLSTICE_ENABLED` | `true` | Enables the summer solstice marker on the dashboard on 21 June: the sun and its rays (☀️ 🌞) rise from the bottom of the page, in gold and amber. Calendar-only — it fires whoever is in. Uses the vendored canvas-confetti library; the storm short-circuits entirely when `prefers-reduced-motion: reduce` is set. |
| `WINTER_SOLSTICE_ENABLED` | `true` | Enables the winter solstice marker on the dashboard on 21 December: snowflakes and a snowman (❄️ ⛄) fall through the page, in pale blue and silver. Calendar-only — it fires whoever is in. Uses the vendored canvas-confetti library; the storm short-circuits entirely when `prefers-reduced-motion: reduce` is set. |
| `CALENDAR_BIRTHDAYS_ENABLED` | `true` | Emits one `🎂 <member>'s birthday` all-day VEVENT per active member whose birthdate is set, with `RRULE:FREQ=YEARLY` so the event recurs every year on the calendar client (issue #60 follow-up). The year of birth never reaches the .ics output — only MM-DD lands in the SUMMARY. Set to `false` to disable the feature without touching the other event kinds (HAT / leave / WFH / holiday). |
| `CHRISTMAS_THEME_ENABLED` | `true` | Enables the Christmas theme between **18 and 24 December inclusive** — the window is calendar-driven, so it switches itself on and off without an operator action. The theme re-skins every page (dashboard, team, leave, swaps, WFH, calendar, login): a deep-green-to-cranberry gradient in place of the indigo one, gold accents on the card rims and primary buttons, a CSS-only falling-snow overlay, a Santa hat in place of the top hat, and a "Merry Christmas" banner. Set to `false` to keep the standard theme all year. The snow is CSS-only (no extra asset, no JavaScript) and is switched off entirely when `prefers-reduced-motion: reduce` is set. |

#### Calendar and meetings

| Variable | Default | Notes |
| --- | --- | --- |
| `MEETINGS_TIMEZONE` | `Europe/Oslo` | Used when generating meeting events. An invalid value falls back to **UTC**, not to `Europe/Oslo` — check the spelling of the zone if the meetings land an hour off. The zone database travels inside the binary, so the zone resolves the same way in the container and on a host without a system tzdata package. |
| `MEETINGS_TEAMS_URL` | none | Teams join URL included in meeting events. |
| `MEETINGS_TEMPLATE_TEXT_PATH` | built-in template | Optional text/template override for meeting descriptions. |
| `MEETINGS_TEMPLATE_HTML_PATH` | built-in template | Optional html/template override for meeting descriptions. |
| `MEETINGS_LINKS` | none | Comma-separated shared links for meeting events. |
| `MEETINGS_LINKS_MORNING` | falls back to `MEETINGS_LINKS` | Overrides links for Tue-Fri morning shuffle meetings. |
| `MEETINGS_LINKS_PROJECT` | falls back to `MEETINGS_LINKS` | Overrides links for Monday project shuffle meetings. |
| `SUPPORT_DAY_LINKS` | none | Extra links included in support-duty calendar events. |
| `SUPPORT_DAY_SHUFFLE_SEED` | `support-rota-presence` | Salt for the per-day stable randomisation in support/leave/holiday templates. |
| `SUPPORT_ASSIGNMENT_TEMPLATE_TEXT_PATH` | built-in template | Optional text/template override for support assignment descriptions. |
| `SUPPORT_ASSIGNMENT_TEMPLATE_HTML_PATH` | built-in template | Optional html/template override for support assignment descriptions. |
| `LEAVE_TEMPLATE_TEXT_PATH` | built-in template | Optional text/template override for leave event descriptions. |
| `LEAVE_TEMPLATE_HTML_PATH` | built-in template | Optional html/template override for leave event descriptions. |
| `HOLIDAY_TEMPLATE_TEXT_PATH` | built-in template | Optional text/template override for holiday descriptions. |
| `HOLIDAY_TEMPLATE_HTML_PATH` | built-in template | Optional html/template override for holiday descriptions. |

#### Leave requests

| Variable | Default | Notes |
| --- | --- | --- |
| `LEAVE_PLANNING_MONTHS` | `12` | How far ahead leave may be requested, in months. A request for a later date is refused with a 400 in the API and an error in the web form. Admins may still file a request for a date that has already passed (backfilling an absence). |

#### Significant Dates

The significant dates are the workplace dates people must not miss — the deadline
for proposing leave for a given period, the day the office closes for maintenance.
An admin manages them at runtime on `/admin/dates`; see
[`docs/SIGNIFICANT_DATES.md`](docs/SIGNIFICANT_DATES.md).

| Variable | Default | Notes |
| --- | --- | --- |
| `SIGNIFICANT_DATES_AHEAD_DAYS` | `7` | How many days before a significant date it becomes visible on the dashboard, the leave-request form and the leave requests list. An item's own lead time overrides it. The comparison is on UTC dates, so a deadline stays visible through the end of its due day. |

#### Holidays and database

| Variable | Default | Notes |
| --- | --- | --- |
| `HOLIDAY_URLS` | none | Comma-separated holiday iCal feed URLs. If unset, holiday support is effectively disabled. |
| `HOLIDAY_WORKING_DATES` | none | Comma-separated dates that are working days even when a holiday feed lists them (e.g. `12-24, 12-31`). `MM-DD` applies to that day in every year; `YYYY-MM-DD` applies to that date only. A listed date gets a duty row, no "Office Closed" event and no holiday badge. Invalid entries are logged and skipped. |
| `MIGRATIONS_PATH` | auto-detected | Optional absolute or relative path to the migrations directory. If unset, the app searches common repo-relative locations, and falls back to the migrations compiled into the binary. |
| `DATABASE_PATH` | `support_rota.db` in the working directory | The SQLite database file to open. A path that does not exist is a **hard error**: the app refuses to create an empty database at a named path, because an empty rota looks exactly like data loss while the real database sits untouched next to it. Create the file (and make it writable by the app's user) before pointing `DATABASE_PATH` at it. |

#### Notifications

The notification subsystem (`internal/notify/`) is configured entirely
from env vars. The two design knobs are **enable email delivery** and
the **per-event template overrides**; see [`docs/NOTIFICATIONS.md`](docs/NOTIFICATIONS.md)
for the full reference (what fires when, the unsubscribe flow, the
"add a new channel" checklist, ops queries for the outbox).

| Variable | Default | Notes |
| --- | --- | --- |
| `NOTIFY_CHANNELS` | `email` when email is enabled, otherwise `log` | Comma-separated list of channels that receive notifications: `email` and `log`. The list must name at least one channel: an empty list writes no outbox row at all, so every notification would be dropped, and the server now refuses to start with one. |
| `NOTIFY_EMAIL_ENABLED` | `false` | When `true`, the email channel is registered. Required for any email delivery. |
| `NOTIFY_SMTP_HOST` | _none_ | `host:port` of the SMTP server. Required when email is enabled. |
| `NOTIFY_SMTP_USER` | _(empty)_ | SMTP authentication username. Empty = anonymous relay. |
| `NOTIFY_SMTP_PASSWORD` | _(empty)_ | SMTP authentication password. |
| `NOTIFY_SMTP_IDENTITY` | _(empty)_ | `smtp.PlainAuth` identity, passed **verbatim** — there is no fallback to `NOTIFY_SMTP_USER` (the fallback broke Brevo with `535 5.7.8`). Set it only if your provider asks for one. |
| `NOTIFY_SMTP_FROM` | `MadHatter Rota <noreply@example.com>` | The `From:` address (display name + email). |
| `NOTIFY_BASE_URL` | `http://localhost:8080` | Used in templates for "view in dashboard" links. |
| `NOTIFY_PUBLIC_BASE_URL` | _falls back to `NOTIFY_BASE_URL`_ | Externally-visible origin: the absolute URLs in emails (one-click unsubscribe links) and the calendar subscription URLs the page hands out. Should be the public HTTPS host users actually visit. |
| `NOTIFY_OUTBOX_POLL_INTERVAL` | `30s` | How often the outbox worker checks for due rows. |
| `NOTIFY_OUTBOX_MAX_ATTEMPTS` | `7` | After this many failures an outbox row is marked `dead`. With the default backoff that is about 31 minutes of retries. |
| `NOTIFY_OUTBOX_BACKOFF_BASE` | `30s` | First retry delay. Subsequent retries double, capped at 1h. |

#### Error reporting

Runtime failures are reported to a Sentry-compatible error tracker —
Sentry itself, or a self-hosted [Rustrak](https://github.com/rustrak/rustrak-server)
instance, which speaks the same ingest API. The integration lives in
[`internal/errreport/`](internal/errreport/).

| Variable | Default | Notes |
| --- | --- | --- |
| `SENTRY_DSN` | none | The tracker DSN. Reporting is **off** when this is unset — the SDK is never initialised and every capture path is a no-op. A DSN is a project identifier, not a credential (Sentry treats it as public), but it is read from the environment so the same binary can report to a different tracker per deployment. |
| `SENTRY_ENVIRONMENT` | `production` | Environment tag on the events, so a staging instance and the production one can be told apart in the tracker. |

What is reported (see [`internal/errreport/errreport.go`](internal/errreport/errreport.go)):

- **Panics** in a request handler. The panic is recovered, reported with
  its stack, and turned into a `500` — previously the connection simply
  died and the failure was only ever a line in the log.
- **5xx responses** that nothing reported itself. The REST API returns
  its errors through huma, which has no hook for this.
- **Server errors from the web layer** with the *internal* cause attached
  (the constraint name, the query), which the public response
  deliberately does not carry.
- **Failures of the background workers**: the holiday feed fetch, the WFH
  settlement and its past-period purge, the session cleanup and the
  notification that exhausted its attempts. Each reports the error it
  already logs.
- **Panics in the background workers**: reported with their stack and
  then re-raised, so the worker still takes the process down — a silently
  stopped worker is the worse failure — but the tracker sees the crash
  the orchestrator restarts the container for.
- **Failures in the browser**: JavaScript errors, unhandled promise
  rejections and HTMX request failures. The page posts them to
  `POST /errreport`, which forwards them to the tracker with the tag
  `source=frontend`, so a browser failure is tellable apart from a
  server failure at a glance. The event carries the browser's own
  details — the message, the file and line it broke at, the page it
  happened on and the browser's stack — and the id of the signed-in
  colleague, so the operator knows whose browser broke. The endpoint is
  public — a failure on the login page happens before there is a
  session — so it is bounded by a per-client rate limit (10 req/min),
  an 8 KB body cap and a fixed set of forwarded fields: only those
  fields are forwarded, never a cookie or a form value.

Exactly one event is produced per failure — a handler that reported its
own error is not reported again by the status check.

#### Rate limiting

Per-IP token-bucket throttles (see [`internal/ratelimit/`](internal/ratelimit/))
protect the OAuth initiation route and the API token endpoints. The
default bucket sizes are **10 req/min for `/auth/login/{provider}`**
(constants `defaultAuthRateLimit` / `defaultAuthRateRefill` in
[`internal/web/handler.go`](internal/web/handler.go)) and **30 req/min
for `/api/v1/tokens/*`** (constants `defaultTokenRatePerIP` /
`defaultTokenRateRefillS` in [`internal/api/server.go`](internal/api/server.go)).
Excessive requests get a `429` with a `Retry-After` header. These
values are hardcoded today — operator overrides via env vars are
[planned but not wired](https://github.com/inful/madhatter/blob/main/API_AUTH_IMPLEMENTATION.md#roadmap).

The public calendar feeds have their own bucket, keyed on the
**subscription token** rather than the client: the app runs behind the
ingress proxy, so every request arrives from the proxy's address and a
per-client bucket would be one bucket the whole team shares. The
bucket is **30 requests with a refill of 1 per second** (constants
`apiFeedRateBurst` / `apiFeedRatePerSecond` in
[`internal/api/rate_limit.go`](internal/api/rate_limit.go)), and the
web feeds (`/calendar/{token}/…`) and the API feed
(`/api/v1/calendar/{token}/ics`) share it — one subscription token has
one allowance, whichever feed it polls.

Example production setup:

```bash
export SESSION_SECRET="$(openssl rand -base64 32)"

export GITLAB_CLIENT_ID="your-client-id"
export GITLAB_CLIENT_SECRET="your-client-secret"
export GITLAB_REDIRECT_URL="https://your-domain/auth/callback?provider=gitlab"

export HOLIDAY_URLS="https://www.officeholidays.com/subscribe/norway"

export WFH_MIN_ONSITE_PERCENTAGE="50"
export WFH_MAX_DAYS_PER_PERIOD="2"
```

Notes:

- `HOLIDAY_FETCH_INTERVAL` and `HOLIDAY_LOOKAHEAD` are not currently read from environment variables by the application.
- Meeting template and link environment variables are read when calendar output is generated.
- Most other environment variables are loaded during server startup.

### Calendar template overrides

Every calendar event description is rendered through a Go template so deployments can tailor the wording for their team. Two templates are supported per event kind — a `text/template` for the iCalendar `DESCRIPTION` and an `html/template` for the `X-ALT-DESC` (Outlook-friendly). Built-in defaults reproduce the project's hard-coded output, so the templates are entirely opt-in.

#### Environment variables

| Event kind | Text template env var | HTML template env var |
| --- | --- | --- |
| Meeting (morning/project) | `MEETINGS_TEMPLATE_TEXT_PATH` | `MEETINGS_TEMPLATE_HTML_PATH` |
| Support assignment | `SUPPORT_ASSIGNMENT_TEMPLATE_TEXT_PATH` | `SUPPORT_ASSIGNMENT_TEMPLATE_HTML_PATH` |
| Leave | `LEAVE_TEMPLATE_TEXT_PATH` | `LEAVE_TEMPLATE_HTML_PATH` |
| Holiday | `HOLIDAY_TEMPLATE_TEXT_PATH` | `HOLIDAY_TEMPLATE_HTML_PATH` |
| Birthday (#60 follow-up) | `BIRTHDAY_TEMPLATE_TEXT_PATH` | `BIRTHDAY_TEMPLATE_HTML_PATH` |

Setting any of these to a non-existent or syntactically broken file surfaces a 500-style error on the next calendar request. Leave them unset to keep the built-in defaults.

`SUPPORT_DAY_SHUFFLE_SEED` (default `support-rota-presence`) is the salt for the per-day stable randomisation in support, leave, and holiday templates. Change it to decouple those orderings from each other and from the meetings agenda shuffle.

#### The presence snapshot

Support, leave, and holiday templates all share one piece of data: the per-day **presence snapshot** for the event's date. The snapshot is computed once per day per request from the database, so every event rendered for the same date sees identical data. A template can use any of the following fields:

| Field | Type | Notes |
| --- | --- | --- |
| `Date` | `string` | The event's date, `"2006-01-02"`. |
| `IsWeekend` | `bool` | True for Saturday or Sunday. |
| `IsHoliday` | `bool` | True when a holiday is configured for the date. |
| `HolidayName` | `string` | The holiday's name, or empty. |
| `TotalActive` | `int` | Number of active team members. |
| `OnSite` | `[]struct` | Active members not on leave and not WFH. Each entry has `ID`, `Name`, `Email`. |
| `OnLeave` | `[]struct` | Active members on leave that day. |
| `WFH` | `[]struct` | Active members at home that day: an approved WFH row, or a contractual recurring weekday — even when the row for it has not been materialised yet. |
| `HATName` | `string` | The on-call (HAT) member's name, or empty. |
| `HATIsCover` | `bool` | True when the on-call is covering for someone else. |
| `HATMemberID` | `string` | The on-call member's ID. |
| `ShuffledOrder` | `[]struct` | Stable, per-day random order of present members (driven by `SUPPORT_DAY_SHUFFLE_SEED`). |

The same fields are available on every event kind because the data structs embed the snapshot. A holiday template that prints "Office closed — 5 people on-site, 2 on leave, 1 WFH" can do so with one template, and the same template can be reused for the support day to show the day's on-site count.

The WFH count follows the one rule the whole app uses: an approved WFH row, or a contractual recurring weekday — unless the member explicitly withdrew or had that day denied. A calendar feed is read-only: it never materialises recurring rows and never runs the seat-cap picker — the WFH scheduler owns both (it settles every 15 minutes).

#### Per-event data fields

**Support assignment** — `Summary`, `BaseText` (`"Support duty"` plus optional `"(cover)"` / `" (cover) for leave"`), `IsCover`, `IsCoverForLeave`, `Date`, `Links` (same shape as meetings).

**Leave** — `Summary` (`"{MemberName} - {LeaveType}"`), `BaseText` (`"{MemberName} is on leave"` for plain leave, `"{LeaveType} leave for {MemberName}"` for a conference), `MemberName`, `LeaveType`, `StartDate`, `EndDate`.

**Holiday** — `Summary` (`"Office Closed - {Name}"`), `BaseText` (`"Support rota is not scheduled on this day"`), `Name`, `Date`.

**Meeting** (for completeness) — `MeetingName`, `TeamsURL`, `Links`, `Present` (`[]string`), `Away` (`[]string`), `Support`, `Shuffle` (`[]string`), `Agenda` (`[]string`).

#### HTML helpers

The HTML templates for support, leave, and holiday events have two helper functions pre-registered: `{{htmlHeading "Title"}}` produces `<h3>Title</h3>`, and `{{htmlParagraph "Body"}}` produces `<p>Body</p>`. Custom templates can call them, and the built-in defaults use them too.

#### Example: support-day runbook

A deployment wants the support event to include the team's HAT-day runbook, the day-of HAT name, and a quick stats block. Save the following as a file the `SUPPORT_ASSIGNMENT_TEMPLATE_TEXT_PATH` env var points at.

```gotemplate
{{.Summary}}

Runbook: https://runbooks.example.com/hat-day

Day stats: {{.TotalActive}} active, {{len .OnSite}} on site, {{len .OnLeave}} away, {{len .WFH}} WFH.
Today's HAT: {{.HATName}}{{if .HATIsCover}} (cover){{end}}.
```

The same data drives a richer HTML version. Save this as the `SUPPORT_ASSIGNMENT_TEMPLATE_HTML_PATH` target.

```gotemplate
{{htmlHeading .Summary}}
<p>Runbook: <a href="https://runbooks.example.com/hat-day">HAT-day runbook</a></p>

<h4>Day stats</h4>
<ul>
  <li>Active: {{.TotalActive}}</li>
  <li>On site: {{len .OnSite}}</li>
  <li>Away: {{len .OnLeave}}</li>
  <li>WFH: {{len .WFH}}</li>
</ul>

{{if .HATName}}
<h4>Today's HAT</h4>
<p>{{.HATName}}{{if .HATIsCover}} (cover){{end}}</p>
{{end}}

{{if .IsHoliday}}
<p><em>Office is closed today for {{.HolidayName}}.</em></p>
{{end}}
```

#### Example: holiday template with coverage

A deployment wants the holiday event to list who would normally be on site.

```gotemplate
Office closed: {{.Name}}

If we were open today, we'd have {{len .OnSite}} on site, {{len .OnLeave}} on leave, and {{len .WFH}} WFH.
Stable order for the day: {{range .ShuffledOrder}}{{.Name}} {{end}}
```

#### Example: leave template

A deployment wants the leave event to include a back-to-work reminder.

```gotemplate
{{.BaseText}}

Back-to-work checklist: https://handbook.example.com/back-to-work
```

#### Notes

- The HTML template should output a HTML fragment; the calendar library wraps it in `<html><body>...</body></html>`.
- Long lines in iCalendar files are folded per RFC 5545. This is normal.
- `MEETINGS_LINKS` and `SUPPORT_DAY_LINKS` are trusted deployment input. If you use raw HTML anchors, they are included as-is.
- If `MEETINGS_LINKS_PROJECT` / `MEETINGS_LINKS_MORNING` are set, they override `MEETINGS_LINKS` for their respective events.

### Development Mode
For local development without OAuth setup:
```bash
./support-rota serve 8080 --development
```
This uses a fake OAuth provider that automatically creates an admin user.

## API Reference

The full API surface is published as an OpenAPI document at `GET /openapi.json` (HUMA generates it from `internal/api/operations.go`, which is the source of truth); the interactive page at `GET /docs` is served in development mode only. Every `/api/v1/*` operation except the holidays endpoints and the per-token calendar feeds requires an authenticated user — see [API Authentication](#api-authentication) below for how to obtain a bearer token.

The table below summarises the route groups; the OpenAPI doc has the exact request/response shapes and admin requirements.

| Route group | Path prefix | Auth | Notes |
| --- | --- | --- | --- |
| Team | `/api/v1/team` | session or bearer | Full CRUD; write paths require admin. |
| Leave | `/api/v1/leave` | session or bearer | Full CRUD; write paths require admin. `/api/v1/leave/proposals` lists the caller's own requests and `/api/v1/leave/proposals/{id}/cancel` withdraws one. |
| Schedule | `/api/v1/schedule/generate` | bearer, admin | Regenerate the schedule for a date range. |
| Calendar | `/api/v1/calendar/subscribe` | session or bearer | Create a personal ICS subscription. |
| WFH | `/api/v1/wfh` | session or bearer | Full WFH lifecycle (ad-hoc, recurring, assigned, swap). |
| Swaps | `/api/v1/swaps` | session or bearer | HAT-day swap requests (create / list / accept / reject / cancel / admin-delete). Sends the same notifications the web page does. |
| API tokens | `/api/v1/tokens` | session or bearer | Generate / list / revoke bearer tokens. |
| Holidays | `/api/v1/holidays` | **public** | The only public `/api/v1/*` endpoints. |
| Presence | `/api/v1/presence/today` | session or bearer | Today's on-site / leave / WFH roster. |

### API Authentication

Every protected `/api/v1/*` endpoint accepts either the `session_token` cookie (same as the web UI) or `Authorization: Bearer <token>`. Generate a token with the web UI (User menu → API tokens) or directly:

```bash
curl -X POST http://localhost:8080/api/v1/tokens/generate \
  -H "Cookie: session_token=<session-cookie>" \
  -H "Content-Type: application/json" \
  -d '{"name": "my-cli-token", "expiry_days": 30}'
```

The plaintext token is shown once. List your tokens with `GET /api/v1/tokens` and revoke with `DELETE /api/v1/tokens/{id}`. See [`API_AUTH_IMPLEMENTATION.md`](API_AUTH_IMPLEMENTATION.md) for the design notes and security model.

### OpenAPI Documentation

- `GET /openapi.json` (and `/openapi.yaml`) - the OpenAPI document, auto-generated by HUMA from `internal/api/operations.go`. Always served.
- `GET /docs` - the interactive OpenAPI page. **Development mode only**: it loads the Stoplight documentation bundle from `unpkg.com`, so it runs a third-party script on the app's own origin. The production server does not serve it, and the spec above is the part an API consumer actually needs.

## Web Interface

The full route table is in [`internal/web/routes.go`](internal/web/routes.go) — that's the source of truth and changes whenever a route is added. The summary below groups the routes by role; the registration table in `routes.go` has the exact path, method, and middleware for each one.

### Public

- `/` - Dashboard (the only public route in production; shows today's roster and upcoming presence)
- `/login` - Login page (redirects to OAuth provider)
- `/auth/login/{provider}`, `/auth/callback`, `/auth/logout` - OAuth flow
- `/calendar/{token}/ics`, `/calendar/{token}/team.ics`, `/calendar/{token}/meetings.ics`, `/calendar/{token}/meetings/{date}.html` - per-member calendar feeds (token in URL is the auth)
- `/help` - In-app help and env-var reference
- `/unsubscribe`, `/unsubscribe/resume` - one-click email unsubscribe (HMAC token in the URL is the auth)

### Authenticated (any user)
- `GET /leave/planning` — redirects to `/leave/requests`. The shared planning board is gone: the requests page's chart answers the same question over the whole horizon, and its month zoom is the board's view.
- `GET /leave/requests` — every leave request at once, whoever asked for it and whatever became of it, with a status filter and the leave Gantt chart over the planning horizon (`?zoom=day|week|month|quarter`, default `week`; an unrecognised value shows the week view).
- `GET /leave/impact` — the on-site impact strip for a proposed range (used by the request form).

- `/leave/report`, `/leave/report-sick`, `/leave/manage`, `/leave/{id}/edit`, `/leave/{id}/delete` — a member may edit their own leave record (its type, not its dates: the dates are what an admin approved, so a member who wants different dates files a request instead); an admin may edit any leave.
- `/calendar` - personal subscription management
- `/swaps`, `/swaps/{id}/{accept,reject,cancel}` - HAT-swap requests
- `/wfh`, `/wfh/request`, `/wfh/report-today`, `/wfh/today/on-site`, `/wfh/on-site` - WFH self-service
- `/wfh/{id}/{cancel,withdraw,swap}`, `/wfh/swap/inbox`, `/wfh/swap/{swapId}/{accept,reject,cancel}` - WFH swap flow

### Admin
- `GET /admin/leave/queue` — leave requests waiting for a decision, with the on-site guidance for each day, the approve / decline actions, and the leave Gantt chart (`?zoom=day|week|month|quarter`, default `week`; an unrecognised value shows the week view): click a bar to jump to the request it belongs to.

- `/team` (list/add), `/team/{id}/{edit,recurring-wfh,permanent-wfh,exempt,delete}` - team management
- `/team/users/{id}/{admin,approve,deny,deactivate,reactivate}` - user approval and role management (the first user becomes admin automatically; subsequent users need approval from an existing admin before they can sign in)
- `/schedule/generate` - regenerate the schedule
- `/admin/database/backup`, `/admin/database/restore` - database backup and restore
- `/calendar/subscriptions`, `/calendar/subscriptions/cleanup` - manage all subscriptions. A subscription nobody polls for 90 days is reaped by the daily cleanup; the cleanup button does the same on demand
- `/admin/wfh`, `/admin/wfh/{id}/reassign`, `/admin/wfh/{set,clear,settle,purge}` - WFH admin and lifecycle
- `/admin/dates`, `/admin/dates/{id}`, `/admin/dates/{id}/delete` - the significant dates: the workplace dates people must not miss, added and edited at runtime
- `/swaps/{id}/delete` - admin-delete a swap

### Features
- **Dashboard**: Shows today's assignment, upcoming presence, current/next week, holidays
- **Team Management**: Add/remove team members, triggers schedule updates
- **Leave Reporting**: Unified leave types with automatic cover assignment
- **Schedule Generation**: Dual-mode via the web form's checkbox (fill gaps vs. regenerate)
- **Calendar Subscriptions**: Copy button with clipboard API and visual notifications
- **WFH Admin Override**: An admin can set a member's WFH for a date or for a range of dates (`POST /admin/wfh/set`), and clear it again (`POST /admin/wfh/clear`), whatever state the row is in. The set bypasses the quota and the on-site floor, and the days it sets survive a leave approval. The admin list on `/admin/wfh` shows the last 90 days and the next 90 in every state, minus the member's contractual recurring days.

## CLI Commands

### Version
```bash
./support-rota version
```
Prints the build identity (version, commit, build time) the release
pipeline injects through ldflags. It touches no state — it does not
open the database — so it is safe to run anywhere.

### Server
```bash
./support-rota serve 8080
./support-rota serve 8080 --development
./support-rota serve 8080 --reassign-covers=false   # skip the startup cover-reassignment
```

The port is a positional argument, not a flag: `serve --port 8080`
is an error ("unknown flag --port").

### Team Management
```bash
./support-rota team add "Name" email@example.com
./support-rota team list
```

`team add` refuses an address that is not an address: a typo wrote a member row nobody can receive on, and the person could never sign in. The address must be the bare address — `alice@example.com`, not `Alice <alice@example.com>` — because the sign-in looks the member up by the address. Every command except `serve` also refuses a database that is not there — the CLI's default path is relative, so a command run in the wrong folder used to create an empty database in that folder and work on that.

### Leave Management
```bash
./support-rota leave list
```

### Schedule
```bash
./support-rota schedule generate <YYYY-MM-DD> <YYYY-MM-DD>
./support-rota schedule view <YYYY-MM-DD>
```

`schedule generate` refuses a range longer than a year, and a range
that ends before it starts: the engine writes one assignment per day,
so an unbounded range fills the rota with years nobody asked for. A
refused range exits 1 with the reason and writes nothing.

### Calendar
```bash
./support-rota calendar subscribe email@example.com
./support-rota calendar export email@example.com output.ics
```

`calendar subscribe` prints the feed URL built from the app's public
origin (`NOTIFY_PUBLIC_BASE_URL`, falling back to `NOTIFY_BASE_URL`),
so the URL points at the server the subscriber's calendar client can
reach — not at the machine the command ran on. `calendar export` writes
an .ics file from the member's assignments and creates no subscription.

### WFH Management
```bash
# Dry-run by default; prints the cutoff and how many rows would be deleted.
./support-rota wfh purge

# Commit the deletion.
./support-rota wfh purge --apply

# One-off catch-up clean with a custom cutoff.
./support-rota wfh purge --before <YYYY-MM-DD> --apply

# Report WFH for today (settled inline against the on-site floor).
./support-rota wfh report <member-id-or-email>
```

The cutoff defaults to the start of the previous quota period (computed from `WFH_PERIOD_ANCHOR` and `WFH_PERIOD_DAYS`). The same operation is exposed at `GET /admin/wfh/purge` for a preview and `POST /admin/wfh/purge` to commit from the web UI. Errors with `WFH feature is disabled` when `WFH_ENABLED=false`.

### Database backup and restore (CLI)

Mirrors the web UI's `/admin/database/backup` and `/admin/database/restore` so scripted operators (cron, systemd timers, ansible) can snapshot and restore without going through a browser.

```bash
# Take a consistent SQLite snapshot to <path>. Refuses to overwrite
# an existing file; pass --force to clobber.
./support-rota backup /var/backups/support-rota-$(date -F).db

# Validate a candidate backup without mutating the live database.
# Same validation the web UI runs in the review step before apply.
./support-rota restore /var/backups/support-rota-2026-09-30.db

# Validate, then commit. Re-runs the same validation gate the web
# UI applies before flipping to the apply step; a failed validation
# aborts without touching state.
./support-rota restore /var/backups/support-rota-2026-09-30.db --apply
```

`backup` produces a 0o600 SQLite snapshot via the same `VACUUM INTO` the web handler uses — the file is a drop-in replacement for the one downloaded from `/admin/database/backup`. The snapshot is written to a temp file next to the target and renamed into place, so a failed run leaves the previous backup intact. `restore` reads the candidate, validates against the live schema, and (with `--apply`) commits. By default it validates only, so an operator can dry-run before committing. Empty input is refused with a clear error before any database method is dispatched. Restore is capped at 50 MB to match the web handler's upload ceiling.

Two guards keep a backup from becoming a data-loss event:

- **Every command except `serve` refuses a database that is not there.** The CLI's default path is relative, so a `backup` run in the wrong folder used to create an empty database in that folder and write a snapshot of it — a backup that looked successful and held nothing. The server still creates the database on its first run; the other commands stop with `does not exist — refusing to work on a database that is not there`.
- **A restore refuses a backup with no team members.** An empty file passes every other check (its schema is migrated up to the live version and then matches it table for table), so the operator was told *Validation succeeded* for a backup of nothing — and the apply then emptied every table of the live rota.

### Cover reassignment

`reassign-covers` re-runs the cover-assignment algorithm against every leave in the database. The operation is idempotent on a steady-state rota, so it's safe to invoke at any time — including to confirm a deploy. The same logic also runs automatically on every `serve` startup unless `--reassign-covers=false` is passed.

The pass repairs the rota: it creates the cover for a leave day that has none, and removes a cover whose person on leave no longer covers that day. It does **not** move a cover that is still valid — the leave-report path and this pass compute the cover from different rotation anchors, so a pass that re-pointed them would change who is on HAT for a day on every deploy. A cover is only moved when the person covering can no longer serve (they left the team, or they are on leave that day).

```bash
# Run on demand.
./support-rota reassign-covers
```

A leave that could not be processed is named on stderr and the command exits 1: the covers for that leave are missing, and a cron job that reports success while covers are missing is worse than one that reports the failure.

### HAT Swap Repair

`swap reconcile` is the historical-repair path for swaps accepted before v0.32.5 (which used the captured swap pair) and v0.32.3 (which protected swap-set rows from the cover scheduler). It rewrites `rota_assignments.member_id` and `is_swapped` on both sides of an accepted swap so the assignments match the swap record. Future swaps already use the new code paths; this command is for repairing the historical state.

```bash
# Dry-run a single swap by ID — reports drift without mutating.
./support-rota swap reconcile --id=<swap-id>

# Commit the reconciliation.
./support-rota swap reconcile --id=<swap-id> --apply

# Walk every accepted swap in the database (dry-run by default).
./support-rota swap reconcile --all

# Commit every drifted swap in one pass.
./support-rota swap reconcile --all --apply
```

The output lists each swap with a per-side drift report (`member_id: old → new`, `is_swapped: old → new`, or `<none>` if the row already matches). The command is idempotent — re-running on an already-reconciled swap produces no drift. `--id` and `--all` are mutually exclusive. A swap that could not be reconciled is printed as an `ERROR` line and the command exits 1 — the bulk walk still reports every other swap's drift in the same pass.

### Migration Status

`migrate status` reports the migration state of `support_rota.db` *without* applying pending migrations — useful when a deployment is suspected to have missed a migration, or when a schema is reported dirty. Migrations auto-apply on every `serve` startup, and **only** there: every other command opens the database without touching the schema, so a backup taken while the server is running can no longer change the schema underneath it. `migrate status` is read-only and works even when the database refuses to advance (e.g., a dirty `schema_migrations` row). A fresh database therefore needs one server start before the write commands work.

```bash
./support-rota migrate status
```

Sample output on a healthy database:

```
Database: support_rota.db
  Applied version: 29
  Dirty:           false
  Latest known:    34
  Pending:         5
  Migration set:   migrations/ directory
```

`Latest known` and `Pending` are counted against the migration set the
server will apply: the files in the `migrations/` directory next to
the binary when there is one, the set compiled **into** the binary
otherwise. The release tarball ships the binary alone — the
migrations travel inside it — so a tarball install reports:

```
Database: support_rota.db
  Applied version: 29
  Dirty:           false
  Latest known:    34
  Pending:         5
  Migration set:   embedded in the binary

The release tarball ships its migrations inside the binary:
there is no migrations/ directory next to the binary, so the
server applies the embedded set.
```

When the database is dirty the command prints a recovery hint with the SQL to clear the flag:

```
Database: support_rota.db
  Applied version: 24
  Dirty:           true
  Latest known:    34
  Pending:         10
  Migration set:   migrations/ directory

WARNING: the database is in a dirty state. golang-migrate
refuses to advance past a dirty schema; inspect the failing
migration manually, then clear the flag with:
  UPDATE schema_migrations SET dirty = 0;
```

## Development

### Code Quality Standards
- **Linter**: golangci-lint v2 with 0 issues allowed (CI pins v2.12.2 — a local run with a different version can report findings CI does not)
- **Cyclomatic Complexity**: Maximum 10 per function
- **Formatting**: gofumpt compliant
- **Comments**: All comments end with periods (godot)
- **Tests**: testify assertions (testifylint compliant)

### Running Tests
```bash
# All tests
go test ./... -v -cover

# Specific package
go test ./internal/database -v

# With race detector
go test -race ./...
```

### SQLC Generation
```bash
# Generate type-safe SQL code
export PATH=$PATH:$(go env GOPATH)/bin
sqlc generate

# Run database tests
go test ./internal/database -v
```

### The Interface Audit
`.claude/skills/ui-audit/SKILL.md` audits how the app looks and how it
behaves: it stands the app up with a fixture, sweeps every page at
phone, tablet and laptop widths, and reports the findings ranked. It
needs data to look at, and `cmd/seed` writes it:

```bash
# A fixture: a team, leave in every state, WFH days, a rota, a swap
go run ./cmd/seed /tmp/audit.db
```

The skill is a procedure, not a command: an agent reads it and follows
it. Run it before a release, and after a change that touches the
interface.

### Linting
```bash
# Check for issues
golangci-lint run

# Auto-fix issues
golangci-lint run --fix
```

## Testing

### Test Coverage
The Support Rota System maintains comprehensive test coverage across all components:

- **Database Layer**: 95%+ coverage with dynamic date handling
- **Authentication**: 90%+ coverage including OAuth flows and session management
- **Rota Engine**: 100% coverage for scheduling algorithms
- **API Handlers**: 85%+ coverage for all endpoints
- **Web Handlers**: 80%+ coverage for UI functionality

### Test Improvements
Recent comprehensive test coverage work included:

1. **Fixed Compilation Errors**: Resolved unused imports, invalid struct fields, and duplicate functions in `handlers_test.go`
2. **Fixed Test Logic**: Updated provider configurations, URL patterns, and error message assertions
3. **Dynamic Date Handling**: Converted all hardcoded dates to use relative dates based on `time.Now()` to prevent test failures
4. **Foreign Key Constraints**: Added proper user creation before session creation to satisfy constraints
5. **Variable Naming**: Improved descriptive variable names in complex test scenarios
6. **Security Fixes**: Added bounds checking to prevent potential security issues

### Running Specific Tests
```bash
# All tests with coverage
go test ./... -v -cover

# Auth package tests
go test ./internal/auth -v

# Database package tests
go test ./internal/database -v

# Rota package tests
go test ./internal/rota -v

# Web package tests
go test ./internal/web -v

# Race detector on all tests
go test -race ./...
```

### Test Quality Standards
- All tests use testify assertions (`require.NoError`, `assert.Equal`)
- Testifylint compliant
- Co-located with source files
- Dynamic dates to prevent brittleness
- All error paths tested
- Foreign key constraints properly handled

## Deployment

### Database backup and restore

Admin users can take a live SQLite snapshot from the web UI:

- `GET /admin/database/backup` — downloads a `.db` file copy of the running database (the route holds a short lock; large databases may briefly block reads).
- `GET /admin/database/restore` — upload a previously downloaded `.db`. The route validates compatibility (current migration version, schema match).
- `POST /admin/database/restore` — validates the uploaded `.db` against this installation. It never applies it.

A restore replaces every table — sessions, queued notifications and all — so it can only be applied with the server stopped, from the CLI: `./support-rota restore <file> --apply`. The running server holds a `<db>.lock` file next to the database, and the CLI refuses to restore while that lock is held.

The same operations are also exposed on the CLI for scripted operators — see [Database backup and restore (CLI)](#database-backup-and-restore-cli):

```bash
./support-rota backup /var/backups/support-rota-$(date +%F).db
./support-rota restore /var/backups/support-rota-$(date +%F).db --apply
```

For scripted backups without the binary on the server, copy the file out of band while the server is stopped, or use SQLite's `.backup` command while it's running:

```bash
sqlite3 support_rota.db ".backup /var/backups/support-rota-$(date +%F).db"
```

All three paths produce a file you can drop onto the restore page (web UI or CLI).

### Single Binary
```bash
go build -o support-rota
./support-rota serve 8080
```

### Docker

The published image is `ghcr.io/inful/madhatter:<version>`. Its
entry point is the server, so the container needs no command:

```bash
# The database lives in the container's working directory unless
# DATABASE_PATH says otherwise. A named volume keeps it across
# restarts and upgrades.
docker run -d --name madhatter \
  -p 8080:8080 \
  -e SESSION_SECRET="$(openssl rand -base64 32)" \
  -v madhatter-data:/home/madhatter \
  ghcr.io/inful/madhatter:latest
```

To keep the database on the host, point `DATABASE_PATH` at it. The
file has to exist before the container starts — the app refuses to
create an empty database at a named path — and it has to be writable
by the container's unprivileged user (uid 100, gid 101 in the
published image):

```bash
sudo mkdir -p /srv/madhatter
sudo touch /srv/madhatter/support_rota.db
sudo chown 100:101 /srv/madhatter/support_rota.db

docker run -d --name madhatter \
  -p 8080:8080 \
  -e DATABASE_PATH=/data/support_rota.db \
  -e SESSION_SECRET="$(openssl rand -base64 32)" \
  -v /srv/madhatter:/data \
  ghcr.io/inful/madhatter:latest
```

Building an image from source: use the `Dockerfile` in this repository —
it is the one the release pipeline builds, and it is kept in step with
it. Copy it rather than writing your own: the base image is pinned by
digest on purpose ("latest" silently changes the libc and the CA store
under the binary), and the entry point is the name GoReleaser gives
the binary.

```bash
docker build -t madhatter:local .
```

### Kubernetes

The image is the one the release pipeline builds, and the server is
its entry point, so the container needs no command. Two probe endpoints
are served on the app's own port, for the orchestrator's liveness and
readiness probes:

| Endpoint | Answers | Checks |
|---|---|---|
| `GET /healthz` | `200 ok` | nothing — the process answered |
| `GET /readyz` | `200 ready` / `503 not ready` | the database answers |

The liveness probe deliberately does not touch the database: a broken
database is not fixed by restarting the pod (the database is a file on
a volume), so a liveness probe that failed on it would restart a pod
in a loop. The readiness probe is where the database check belongs.

```yaml
livenessProbe:
  httpGet:
    path: /healthz
    port: 8080
  initialDelaySeconds: 5
  periodSeconds: 10
readinessProbe:
  httpGet:
    path: /readyz
    port: 8080
  initialDelaySeconds: 2
  periodSeconds: 5
```

Neither endpoint needs a session or a token — the probes are the one
caller that has no credentials. A failing readiness probe answers
`not ready` and nothing more: the reason is in the pod's log, not in
the response, because the endpoint is as public as the web UI.

The database lives on a volume. `DATABASE_PATH` points at the file,
and the file has to exist before the container starts — the app
refuses to create an empty database at a named path — and it has to be
writable by the container's unprivileged user (uid 100, gid 101 in the
published image).

One replica, one writer: the running server holds a `<db>.lock` file
next to the database, so a second pod on the same volume cannot serve
the same rota.

### Systemd Service
```ini
[Unit]
Description=Support Rota System
After=network.target

[Service]
Type=simple
User=supportrota
WorkingDirectory=/opt/support-rota
ExecStart=/opt/support-rota/support-rota serve 8080
Restart=always

[Install]
WantedBy=multi-user.target
```

## Security Considerations

### Session Management
- Tokens are hashed with SHA-256 before storage
- Sessions expire after 24 hours by default
- Secure cookies with HttpOnly and SameSite flags

### API Tokens
- The `api_tokens` table holds them, hashed with SHA-256 before storage
- **The provider's OAuth token is not kept.** The app authenticates with it, reads the user's profile with it and issues a session from it; it never refreshed the token and never called the provider with it again, so a stored token was a credential for every member that nothing read. Generate an API token via the web UI (User menu → API tokens) or `POST /api/v1/tokens/generate`. See [API Authentication](#api-authentication).

### Database
- Foreign keys must be enabled manually
- File permissions should be set to 600
- Regular backups recommended

### Production Checklist
- [ ] Use HTTPS for all connections
- [ ] Set strong `SESSION_SECRET`
- [ ] Configure OAuth providers with exact callback URLs
- [ ] Restrict access to OAuth provider base URLs
- [ ] Set appropriate file permissions on database
- [ ] Enable regular database backups

## Troubleshooting

### Common Issues

#### "No OAuth providers configured"
**Solution**: Set at least one provider's environment variables or use `--development` flag

#### "Invalid redirect URI"
**Solution**: Ensure `app_url` in config matches your actual domain

#### Schedule gaps
**Solution**: Check that team members are active and dates are business days

#### Calendar subscription not working
**Solution**: Verify token exists in database and user has assignments

## Documentation

A navigable map of every Markdown file in this repo — one-line descriptions, audience, last-touched dates, and accuracy status — lives in [DOCS_INDEX.md](DOCS_INDEX.md). Start there if you don't know which doc you need.

## Support

For issues or questions:
1. Check [DOCS_INDEX.md](DOCS_INDEX.md) — the docs index lists where to look for each topic.
2. Check the logs for error messages
3. Verify configuration syntax
4. Test OAuth flow manually
5. Check database schema matches expected structure

## License

[Add license information here]

## Contributing

[Add contribution guidelines here]