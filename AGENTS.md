# AGENTS.md

This file provides guidance to agents when working with code in this repository.

## Project Overview

**Support Rota System** - A comprehensive support duty management system with automatic scheduling, leave management, calendar subscriptions, and OAuth2 authentication.

## Technology Stack

- **Language**: Go 1.26
- **API Framework**: HUMA v2 with go-chi/chi router
- **Web Framework**: HTMX (server-side rendering)
- **Database**: SQLite (github.com/ncruces/go-sqlite3)
- **CLI Framework**: Kong
- **Authentication**: OAuth2 (Forgejo, GitLab)
- **Calendar Format**: ICS (iCalendar)
- **SQL Generation**: sqlc for type-safe SQL
- **Linter**: golangci-lint version v2.12.2 (the version CI pins in `.github/workflows/ci.yml` — a local run with a different version can report findings CI does not)

## Non-Obvious Project-Specific Information

### Agent instructions

- When working with software libraries, API, third party tools, etc, first check with the context7 mcp for the most up to date documentations.
- For anything that involves complex analysis, planning and designing, use sequential thinking mcp.
- Always use conventional commits; amend if necessary to keep history clean.
- Stage only relevant files for each commit (avoid `git add -A`).
- Fix all `golangci-lint` issues before committing.
- Run the full test suite (`go test ./...`) and ensure it passes before committing.

### Database
- Uses `github.com/ncruces/go-sqlite3` (`sqlite3` driver with embedded SQLite)
- Database file: `support_rota.db`
- **Critical**: Foreign keys must be enabled manually with `PRAGMA foreign_keys = ON`
- All dates stored as DATE strings in format `"2006-01-02"`
- SQLC generates `time.Time` for dates, but existing code uses string dates - use wrapper for compatibility

### Database Migrations
- Uses `golang-migrate/migrate` for schema versioning
- Migration files located in `migrations/` directory at project root
- Migration file naming: `NNNNNN_description.up.sql` and `NNNNNN_description.down.sql`
- Migrations run automatically when the **server** opens the database (`database.New`). Every other command opens it without migrating (`database.Open`), so a CLI command can never change the schema under a running server.
- Migration path resolution uses multiple fallback methods:
  1. `MIGRATIONS_PATH` environment variable
  2. Search up to 3 directories from working directory
  3. Relative to source file location (internal/database -> root)
- Compatible with `github.com/golang-migrate/migrate/v4/database/sqlite` via the `sqlite3` database/sql driver

**Migration Commands:**
```bash
# Migrations run automatically during database.New() — the server's path.
# Other commands use database.Open(), which does not migrate.
# Print migration state without applying (works even on a dirty DB).
./support-rota migrate status

# Create new migration
# File format: migrations/NNNNNN_description.{up,down}.sql
```

**Key Migration Files:**
- `migrations/` - All migration files
- `internal/database/migrate.go` - Migration runner and utilities
- `internal/database/db.go` - Calls RunMigrations() on init

**Migration Functions:**
- `RunMigrations(db)` - Apply all pending migrations
- `GetMigrationVersion(db)` - Get current migration version
- `GetMigrationStatus(db)` - Detailed migration status
- `MigrateToVersion(db, version)` - Migrate to specific version

**Schema Change Workflow:**
1. Create migration files (NNNNNN_description.{up,down}.sql)
2. Update `internal/database/sqlc/schema.sql` to match final state
3. Run `sqlc generate` to update generated code
4. Test migration on existing database
5. Add integration tests to verify schema compatibility
6. Commit migration files, schema.sql, and generated code together

**Important:** Never modify schema.sql without a corresponding migration. Migrations are the source of truth for schema changes.

### CLI Framework
- Uses `github.com/alecthomas/kong` for CLI parsing
- Commands are defined in a struct hierarchy in `cmd/root.go`
- Parsed with `kong.Parse(&CLI)`

### API Framework
- Uses `github.com/danielgtaylor/huma/v2` with `go-chi/chi` adapter
- All API operations must be registered via `huma.Register()`
- OpenAPI documentation auto-generated at `/docs`

### Date Handling
- All dates use Go's reference format `"2006-01-02"` for parsing and formatting
- Database stores dates as DATE strings
- Weekend skipping: `dates.IsWeekend(t)` (internal/dates) — one rule for the whole app
- **The app's day is the UTC day**: read it with `time.Now().UTC().Format("2006-01-02")`, never `time.Now()`. The WFH service, the calendar feeds and the database's own `date('now')` all work in UTC; a server in another timezone would otherwise schedule a different day from the leave rules

### Round-Robin Scheduling
- Engine uses round-robin assignment with weekend skipping
- Covers reference original assignments via `original_assignment_id` foreign key
- **Independent R2 cover rotation**: Cover assignments use a separate rotation from original assignments
- **Static scheduling**: `GenerateMissingDays()` preserves existing assignments and only fills gaps

### Automatic Schedule Maintenance
The system automatically maintains a 14-day rolling schedule using `ScheduleMaintenance` service in `internal/rota/maintenance.go`:

- `EnsureSchedule()` - Creates 14-day rolling schedule automatically
- `GenerateMissingDays()` - Fills gaps while preserving existing assignments ("static as possible" scheduling)
- `RegenerateSchedule()` - Deletes and recreates schedule from scratch
- `HandleTeamChange()` - Updates schedule when team members change
- `HandleLeaveChange()` - Creates cover assignments when members take leave
- Web handlers automatically trigger schedule maintenance on key events

### WFH Recurring Materialization
Recurring-WFH is realized as ordinary approved `wfh_requests` rows with
`is_recurring=1`. The materializer (`internal/wfh/recurring_materializer.go`)
walks a date range, finds each active member's contractual weekdays
(`team_members.recurring_wfh_{mon..fri}`), and inserts any missing rows as
auto-approved. It runs from:
- `SettlePendingRequests` (covers the next `SettlementDays`).
- `handleWFHList` on each page load (covers the current period).
- `EnsureRecurringMaterializedForMember` for a single member.

Idempotent: the `UNIQUE(member_id, date)` constraint and the pre-insert
existence check block duplicates. A user-withdrawn recurring row blocks
re-materialization (the user's intent is preserved).

### WFH Past-Period Purge
The `wfh_requests` table accumulates history forever by default. To keep
the table bounded, the WFH service hard-deletes rows whose `date` is
strictly before the start of the previous quota period. The cutoff moves
forward with the calendar so the same `date < cutoff` SQL works on every
run. Three surfaces invoke the same purge:
- **Scheduler**: `Scheduler.runSettle` calls `Service.PurgePastPeriods`
  after each settlement tick. Gated by `WFH_PURGE_ENABLED` (default `true`)
  AND `WFH_ENABLED` — disabling the feature turns the purge off everywhere.
- **CLI**: `wfh purge [--apply] [--before YYYY-MM-DD]`. Dry-run by default;
  `--before` overrides the period-derived cutoff for one-off cleans. Errors
  with `WFH feature is disabled` when the service is off.
- **Admin web**: `GET /admin/wfh/purge` shows the cutoff + would-delete
  count; `POST` with `confirm=true` commits and redirects to
  `/admin/wfh?wfh_purged=N&cutoff=YYYY-MM-DD` with a flash banner.

`Service.PurgePastPeriods` and `Service.PurgePastPeriodsDryRun` both
short-circuit to `(0, nil)` when `IsPurgeEnabled()` is false. The dry-run
preview uses `Database.CountWFHRequestsBefore` (a `SELECT COUNT(*)`)
so admin GETs never mutate the table. Errors are logged at the scheduler
boundary and never block settlement; the next tick retries.

### Retention: the leave history and the rota
Three tables grew without bound. The daily cleanup (`runDailyCleanup` in
`internal/api/server.go`) now prunes them, each with the same 90-day
horizon the leave records use:

- **`leave_records`**: the finished absences, 90 days after they end.
- **`leave_proposals`**: the decided requests whose absence is gone
  (`Database.DeleteOldDecidedLeaveProposals`). A request still waiting
  for a decision is kept whatever its date, and so is a request whose
  leave is still on file — the leave row points at it, and deleting the
  request would leave the absence without its author.
- **`rota_assignments`**: the rota rows, 90 days old
  (`Database.PruneOldAssignments`). The rota is a rolling window: the
  dashboard reads 20 days, the calendar 90. A cover and the original it
  covers share a date, so one range removes both and the self-reference
  (`ON DELETE SET NULL`) never fires on a row that survives.

The `/leave/requests` page reads the last year of requests by default
(`requestsWindowMonths`); `?from=YYYY-MM-DD` moves the window's start.

### Calendar ICS Generation
- ICS files are generated with 0o600 permissions
- Calendar subscriptions use UUID tokens stored in `calendar_subscriptions` table
- Uses `github.com/arran4/golang-ical` library
- **Calendar event descriptions are templated**. Meetings, support assignments, leave, and holidays each have a `text/template` and an `html/template` override wired through environment variables. Built-in defaults reproduce the previous hard-coded output exactly. Support, leave, and holiday templates share a per-day **presence snapshot** (active count, on-site/on-leave/WFH lists, HAT name, stable random order) computed fresh per request from the database. See the "Calendar template overrides" section of the README for the data model and examples.

### Notifications
- `internal/notify` is the public API producer code uses (`notify.Notifier`). Methods never return an error and never block on network I/O — handlers call them and return.
- Production notifier writes to the `notification_outbox` table (migration 000013). A worker goroutine drains the table, dispatches to the registered channel, and reschedules failures with exponential backoff capped at 1h.
- Today the only delivery channel is **email**, built on `github.com/jordan-wright/email` + `net/smtp` (the `nikoksr/notify/service/mail` shim was dropped because it doesn't expose MIME headers for `List-Unsubscribe`). The architecture is designed for multiple channels: `internal/notify/channels/` is the registry; adding Slack or Teams is a self-contained addition with no producer-code changes.
- Templates are `text/template` (plain text, no multipart) bundled via `//go:embed` and overridable per-event via `NOTIFY_<EVENT>_TXT_PATH` / `_SUBJECT_TXT_PATH` env vars, mirroring the calendar event-template pattern.
- One-click unsubscribe: every email body gets a per-recipient footer link and the email carries `List-Unsubscribe` / `List-Unsubscribe-Post` headers (RFC 8058). Tokens are HMAC-signed with `SESSION_SECRET`; the public one-click endpoint is `GET /unsubscribe?token=…` and the resume endpoint is `POST /unsubscribe/resume`. Per-member state lives in `notification_preferences` (migration 000014); the absence of a row is "default enabled". See `docs/NOTIFICATIONS.md` for the full reference: what fires when, env vars, ops queries, the "add a new channel" checklist.

### Test Structure
- Tests are co-located with source files (e.g., `db_test.go` next to `db.go`)
- All tests use testify assertions
- Testifylint compliant
- **Use testing package helpers**: Always use `t.Setenv()` instead of `os.Setenv()` and `t.Chdir()` instead of `os.Chdir()` in tests
  - These helpers automatically clean up after tests
  - No need for manual defer cleanup functions
  - Prevents environment pollution between tests
  - Enforced by golangci-lint's `usetesting` rule

### Time-Bound Tests (Go 1.25+)
- For any test that waits for time to pass — `time.Sleep`, polling `require.Eventually`, scheduler/ticker tests, goroutine-synchronization tests — use `testing/synctest` instead of real time.
- Real-time tests are slow or flaky. `synctest` provides fake time and `synctest.Wait()` for deterministic quiescence.
- Workflow: wrap the test body in `synctest.Test(t, func(t *testing.T) { ... })`, then replace `time.Sleep` / `Eventually` with `synctest.Wait()` after the operation that triggers async work.
- **I/O is not durably blocking inside a bubble.** For tests that need network I/O, use `httptest.NewServer` (real I/O, run outside the bubble) or inject a stub via a small interface (run inside the bubble).
- **Mutexes are not durably blocking** — do not write tests that block only on a mutex; ensure time/channel/waitgroup is also involved.
- **A test that depends on today's date is time-bound too.** Whether the weekday is a working day, which quota period a date falls in, whether tomorrow is a business day — all of it moves under a test that reads the real clock. Pin the clock inside the bubble and write the dates out:
  ```go
  synctest.Test(t, func(t *testing.T) {
      // Monday, and the first day of a WFH quota period (anchor
      // 2026-01-05, 14-day periods, so this one runs to 2026-03-15).
      testutil.PinClock(t, time.Date(2026, 3, 2, 9, 0, 0, 0, time.Local))
      ...
  })
  ```
  `testutil.PinClock` sleeps to an instant and checks the date landed where the test asked; the bubble's fake clock starts at 2000-01-01 and only advances when every goroutine is durably blocked, so it costs nothing. Build the instant in `time.Local` — a UTC instant is a different date in some timezones.
- **Never work around the real calendar instead of pinning it.** A weekend `t.Skip` is a coverage hole, and "the next business day" / "the next two days in this period" still breaks when the weekday or the period boundary moves — that is how three tests went red here with no code change.
- See `.claude/skills/testing-synctest/SKILL.md` for the full pattern reference, including the durable-block table, the clock-dependent recipe and the migration checklist.
- See `.claude/skills/ui-audit/SKILL.md` for the interface audit: it stands the app up with the `cmd/seed` fixture, sweeps every page at phone, tablet and laptop widths, and reports the findings ranked. Run it before a release and after a change that touches the interface.

### SQLC Migration
**Key files:**
- `sqlc.yaml` - sqlc configuration
- `internal/database/sqlc/` - Generated type-safe code
- `internal/database/*.go` - The hand-written database layer: the queries sqlc does not cover, plus the models
- `SQLC_MIGRATION_GUIDE.md` - Detailed migration documentation

**SQLC Commands:**
```bash
export PATH=$PATH:$(go env GOPATH)/bin && sqlc generate
go test ./internal/database -v
```

**Database Methods** (new for schedule maintenance):
- `GetAssignmentsByDateRange()` - Get assignments within date range
- `GetLatestAssignmentDate()` - Find most recent assignment date
- `DeleteAssignmentsInRange()` - Delete assignments in range for regeneration
- `GetLeaveRecordsByMember()` - One member's leave records, without reading the whole table
- `GetLatestCoPresencePerMember()` - The last day each member was co-present with the cohort, for the whole team at once
- `GetAcceptedSwapsForAssignments()` - The accepted swaps behind a set of assignments, in one query
- `PruneOldAssignments()` - Delete the rota rows older than the retention window
- `DeleteOldDecidedLeaveProposals()` - Delete the decided requests whose absence is gone

### Critical Gotchas

1. **Foreign Keys**: Must be enabled manually with `PRAGMA foreign_keys = ON`
2. **Leave Assignment**: Creates cover records that reference original assignments
3. **Weekend Skipping**: Automatically skipped in scheduling
4. **Calendar Subscriptions**: Require creating a token entry before generating ICS feeds
5. **SQLC Date Handling**: Generates `time.Time` for dates, but existing code uses string dates
6. **SQLC Null Handling**: Uses `sql.NullInt64` for nullable integers - wrapper converts to/from bool
7. **Static Scheduling**: `GenerateMissingDays()` preserves existing assignments and only fills gaps
8. **Template Compatibility**: Dashboard template handles string dates directly (no `.Format` calls)
9. **No Duplicate Days**: Only one assignment per day (original or cover, not both)
10. **Migration Workflow**: Schema changes must be done via migrations - never directly edit db.go
11. **Migration Testing**: Always test both up and down migrations before committing
12. **Migration Path**: Migrations are found via env var, working dir search, or source file location
13. **Schema Synchronization**: Always create migration when updating schema.sql - migrations are source of truth
14. **Integration Testing**: Add integration tests for any new database operations to catch schema issues early

### Authentication System

**OAuth2 Providers**: Forgejo and GitLab (extensible to others)

**Database Tables**:
- `users` - User accounts with OAuth2 metadata
- `sessions` - Active user sessions (tokens are hashed using SHA-256)

**Session Management**:
- Tokens are hashed with SHA-256 before storage
- Sessions expire after 24 hours by default
- Secure cookies with HttpOnly and SameSite flags

**User Roles**:
- **Admin**: First user to login automatically becomes admin
- **Regular**: Subsequent users

**Middleware**:
- `RequireAuth` - Requires authentication
- `RequireAdmin` - Requires admin privileges

**Configuration**: Environment-variable-based OAuth provider settings. Each provider has its own `*_CLIENT_ID`, `*_CLIENT_SECRET`, `*_REDIRECT_URL`, `*_AUTH_URL`, `*_TOKEN_URL`, `*_USERINFO_URL`, `*_SCOPE` variables — see [README: Configuration](../README.md#configuration) and [AUTH_SETUP.md](../AUTH_SETUP.md) for the full list.

**Admin Features**: Team management, schedule generation, leave approval

**User Features**: View schedules, report leave, calendar subscriptions

**Auth Flow**:
1. User clicks login → Redirects to provider
2. Provider callback → Exchange code for token
3. Get user email → Check/create user account (first user becomes admin automatically; subsequent users are created with `is_active=0` and require admin approval via `/team/users/{id}/approve`)
4. Create session → Set secure cookie
5. Middleware validates session on protected routes

**Critical Auth Gotchas**:
- First user to login automatically becomes admin
- Sessions expire after 24 hours by default
- The provider's OAuth token is **not stored**. The app authenticates with it, reads the user's profile with it and issues a session from it; it never refreshed the token and never called the provider with it again, so a stored token was a credential for every member that nothing read. The API uses a separate bearer-token system in the `api_tokens` table — see [API_AUTH_IMPLEMENTATION.md](../API_AUTH_IMPLEMENTATION.md).
- Provider base URLs must be accessible from the server
- Callback URLs must be registered exactly with providers
- Session secret must be strong and kept secure
- Database foreign keys must be enabled for session cleanup
- Admin privileges required for team/leave/schedule operations
- Every `/api/v1/*` endpoint requires an authenticated user (session cookie **or** `Authorization: Bearer <token>`); only `/api/v1/holidays*` and the per-token calendar feeds are public

### Development Mode

The system supports a development mode with fake OAuth authentication:

- **CLI Flag**: `--development` or `--development=true`
- **Command**: `./support-rota serve 8080 --development`
- **Features**: Bypasses full OAuth setup, uses fake provider
- **Web Interface**: Special development login page at `/login`
- **Auto-login**: Creates admin user automatically

This is implemented in:
- `internal/auth/fake_provider.go`
- `internal/auth/fake_provider_test.go`
- `internal/api/server.go` (setupDevelopmentAuth function)

### Web Interface Features

**Calendar Subscriptions**:
- Copy button with clipboard API
- Visual notification system
- Responsive flexbox layout
- One-click URL copying

**Schedule Display**:
- Shows cover badges and leave indicators
- Automatic maintenance triggers
- Presence tracking for next business days

**Automatic Maintenance**:
- Triggers on team changes
- Triggers on leave reports
- Triggers on page loads
- 14-day rolling schedule

**Dual-Mode Schedule Generation**:
- **Fill Gaps** (default): Preserves existing assignments, only fills missing days
- **Regenerate**: Deletes and recreates schedule from scratch

### Holiday Support

**Implementation**: `internal/holiday/` package

**Features**:
- Automatic fetching from iCal URLs
- Background scheduler (daily updates)
- Integration with schedule engine
- API endpoints for status and refresh

**Environment Variables**:
- `HOLIDAY_URLS` - Comma-separated iCal URLs.
- `HOLIDAY_WORKING_DATES` - Comma-separated dates (`MM-DD` for every year, `YYYY-MM-DD` for one date) that are working days even when a feed lists them as holidays. The store's merged view drops them, so the rota, the calendar, the WFH service and the dashboard all treat them as ordinary working days.
- `HOLIDAY_FETCH_INTERVAL` and `HOLIDAY_LOOKAHEAD` are not exposed (the scheduler is configured in code).

**Components**:
- `service.go` - Main service coordinating store and scheduler
- `scheduler.go` - Background job for fetching holidays
- `ical.go` - iCal parsing and fetching
- `store.go` - In-memory holiday storage

## Code Quality Standards

### Linter Configuration
- **Tool**: golangci-lint v2
- **Issues Allowed**: 0
- **Always run with**: `--fix` flag to auto-fix formatting

### Cyclomatic Complexity
- **Limit**: 10 per function
- **Enforcement**: golangci-lint with cyclop rule

### Formatting
- **Tool**: gofumpt
- **Compliance**: Required

### Comments
- **Style**: All comments must end with periods (godot rule)
- **Enforcement**: golangci-lint with godot rule

### Test Assertions
- **Library**: testify
- **Compliance**: testifylint compliant
- **Style**: Use `require.NoError(t, err)` for errors, `assert.Equal(t, expected, actual)` for values

### Testing Strategy
- **Integration Tests**: Must test complete user flows through web handlers
- **Database Tests**: Must verify schema compatibility with current migrations
- **Schema Validation**: Integration tests should catch schema mismatches
- **Example**: `internal/web/handlers_leave_test.go` demonstrates proper integration testing
- **Key principle**: Tests should catch issues that users would encounter

### Web Templates
- **Requirements**: 
  - Include copy functionality for URLs
  - Visual feedback notifications
  - Responsive design
  - HTMX integration

### Code Organization
- **Tests**: Co-located with source files (e.g., `db_test.go` next to `db.go`)
- **Integration Tests**: Separate files with `_integration_test.go` or feature-specific naming
- **Package Structure**: Internal packages for domain logic
- **API Registration**: All endpoints registered in `internal/api/server.go`

## Common Commands

### Build and Test
```bash
# Build
go build -o support-rota

# Run all tests
go test ./... -v -cover

# Run specific package tests
go test ./internal/database -v

# Race detector
go test -race ./...
```

### Code Quality
```bash
# Lint check
golangci-lint run

# Auto-fix issues
golangci-lint run --fix

# Format code
go fmt ./...
gofumpt -w .
```

### SQLC
```bash
# Generate code
export PATH=$PATH:$(go env GOPATH)/bin
sqlc generate

# Run database tests
go test ./internal/database -v
```

### Development
```bash
# Development mode (no OAuth required)
./support-rota serve 8080 --development

# Production mode
./support-rota serve 8080
```

### Migrations
```bash
# Migrations run automatically when the server opens the database
# To check migration status programmatically, use the functions in internal/database/migrate.go

# Create new migration
# 1. Create two files in migrations/:
#    - NNNNNN_description.up.sql (apply changes)
#    - NNNNNN_description.down.sql (rollback changes)
# 2. Use incrementing numbers (e.g., 000001, 000002, etc.)
# 3. Test both up and down migrations
# 4. Update schema.sql to reflect final state (for SQLC)
# 5. Run `sqlc generate` to update generated code

# Example:
# migrations/000002_add_user_preferences.up.sql
# migrations/000002_add_user_preferences.down.sql
```

## File Structure Key

```
madhatter/
├── cmd/
│   └── root.go                    # CLI command definitions
├── internal/
│   ├── api/
│   │   ├── operations.go          # HUMA endpoint registrations
│   │   └── server.go              # HUMA API server + middleware wiring
│   ├── auth/
│   │   ├── config.go              # OAuth configuration
│   │   ├── session.go             # Session management
│   │   ├── middleware.go          # Auth middleware
│   │   ├── fake_provider.go       # Development mode provider
│   │   └── handlers.go            # Auth handlers
│   ├── calendar/
│   │   ├── ical.go                # ICS generation
│   │   └── ical_test.go           # Tests
│   ├── database/
│   │   ├── db.go                  # Database wrapper
│   │   ├── migrate.go             # Migration runner and utilities
│   │   ├── models.go              # Go models
│   │   ├── sqlc/                  # Generated SQLC code
│   │   │   ├── schema.sql         # Database schema snapshot
│   │   │   ├── queries/           # SQL queries
│   │   │   └── *.sql.go           # Generated Go code
│   │   └── leave.go               # Hand-written queries the sqlc layer does not cover
│   ├── e2e/                       # End-to-end test rig
│   ├── envutil/                   # env-var helpers used by service configs
│   ├── holiday/
│   │   ├── service.go             # Main service
│   │   ├── scheduler.go           # Background fetcher
│   │   ├── scheduler_test.go      # Scheduler tests
│   │   ├── ical.go                # iCal parsing
│   │   └── store.go               # In-memory holiday storage
│   ├── notify/                    # Multi-channel notifier (email + log today)
│   │   ├── notify.go              # Public Notifier interface
│   │   ├── events.go              # Event payloads
│   │   ├── channel_notifier.go    # Outbox writer
│   │   ├── outbox_worker.go       # Background drain + retry
│   │   ├── renderer.go            # text/template renderer
│   │   └── channels/              # Per-channel implementations
│   ├── ratelimit/                 # Per-IP token-bucket limiter
│   ├── rota/
│   │   ├── engine.go              # Scheduling engine
│   │   ├── maintenance.go         # Automatic maintenance
│   │   └── *_test.go              # Tests
│   ├── testutil/                  # Shared test helpers (DB fixtures, etc.)
│   ├── version/                   # Build-time identity (Version, Commit, BuildTime)
│   ├── web/
│   │   ├── routes.go              # Web route registrations
│   │   ├── handler.go             # Web UI handlers + auth wiring
│   │   └── templates/             # HTML templates
│   └── wfh/
│       ├── service.go             # WFH request settlement service
│       ├── scheduler.go           # Settlement scheduler
│       ├── service_test.go        # Service tests
│       └── scheduler_test.go      # Scheduler tests (uses synctest)
├── docs/                           # User-facing feature docs (NOTIFICATIONS, ASSIGNED_WFH, …)
├── migrations/                     # Database migrations (golang-migrate)
│   ├── 000001_initial_schema.up.sql
│   ├── 000001_initial_schema.down.sql
│   └── ...
├── plans/                          # Historical and active planning docs
├── sqlc.yaml                       # SQLC configuration
├── go.mod                          # Go dependencies
└── main.go                         # Entry point
```

## Pre-Commit Checklist

Before committing changes, ensure:

1. **All tests pass**: `go test ./... -v`
2. **No linter issues**: `golangci-lint run`
3. **Code formatted**: `gofumpt -w .`
4. **SQLC generated** (if schema/queries changed): `sqlc generate`
5. **Documentation triggers checked**: see [Documentation Triggers](#documentation-triggers) below. For every changed file, identify which docs need updating and include them in the same commit. Stale docs caught later in a release tag are a smell — every change ships with its own docs.
6. **No broken links**: Verify all file references in docs
7. **Security guarantees verified** (if the change touches
   any handler that mutates per-user data): see
   [Security Guarantees](#security-guarantees) below. The
   raw-HTTP safety net must catch the mutation, not just
   the form-body path.

## Security Guarantees

These guarantees are non-negotiable. Every change that touches a
web handler or the API surface must preserve them. They exist
because the UI is a *surface* for the protections — the actual
authorisation must be in the backend so a crafted `curl` request
cannot escalate.

### The contract

1. **The DB never receives an unauthorised write.** Any handler
   that mutates per-user data (create / edit / delete of a row
   scoped to a member or owner) MUST check ownership BEFORE
   parsing the form body. The check fires on the loaded row, not
   on the form's `member_id` field.

2. **Missing session is a hard 401.** A handler MUST refuse with
   `401 Unauthorized` when the session is missing from the
   context. There is no permissive fallback ("if no user, use
   the form value"). The `safeRequireAuth` middleware guarantees
   a user in production; the handler's strict check is defense
   in depth against middleware bypass or future refactors.

3. **Cross-user writes go through the canMutate check, not the
   form value.** A non-admin can only mutate rows they own. A
   tampered form value that re-routes the write to another user
   MUST be silently coerced to the session's own id (e.g.
   `member_id` on leave report) OR cause the request to be
   refused with `403 Forbidden` (e.g. edit/delete of another
   member's row). The choice depends on whether the action is
   *create-with-owner* (coerce) or *modify-existing* (refuse).

4. **Defaults that exist for the test fixture alone are a smell.**
   If a handler has a `if user != nil { ... }` fallback "because
   the legacy test fixture doesn't inject a user", the test
   fixture is wrong — fix the fixture to inject a user. The
   handler's strict check is what catches a real production
   regression.

### How to test it

For every per-user-data mutation the change introduces or
modifies, add **two** safety-net tests, matching the existing
pattern in `internal/web/leave_handlers_test.go`:

- A **form-body test** (the existing test) — exercises the
  handler via the UI-shaped body.
- A **raw-HTTP safety net** — constructs the request via
  `httptest.NewRequest` (the Go equivalent of `curl` with a
  session cookie), bypassing the form/template entirely, and
  asserts:
  - The response is the correct failure status (`401` for
    missing session, `403` for non-owner attempting a modify,
    `3xx` for non-admin attempting a create-with-owner — but
    with the row's `MemberID` forced to self, not the form value).
  - The row on disk is **unchanged** (or, for the create path,
    under the session's own id, not the tampered value).

A bug that lets the request through to the form parse, or
honours the tampered `member_id`, fails the raw-HTTP test
before any UI change is shipped.

### When to add the tests

Any change that adds, removes, or modifies a handler that:
- Creates / updates / deletes a row scoped to a member or owner
- Touches the `member_id` form value path
- Loosens or removes a `canMutate` / `mustGetUser` style check
- Moves a route out of an auth middleware group

If the change is internal-only and doesn't touch those paths,
no new safety-net test is needed — but the existing tests must
still pass, so re-run them.

## Documentation Triggers

Documentation is part of the same commit as the change that requires it — not a follow-up. When the commit lands, the docs in `main` already describe the new behaviour. For every change, walk this table before committing:

| Change category | Files to update | Specific edits |
|---|---|---|
| New or renamed env var in `internal/*/service.go` `LoadConfigFromEnv` | `README.md` config table (env-vars section) and `internal/web/templates/help.html` (config table if the var surfaces in `/help`) | Add a row to the env-var table with default + meaning; if it appears in `help_handler.go`, also add a row to the help config table |
| Existing env var's default changes | `README.md` config table, `help.html` config table, and any in-line doc comment that quotes the old default | Update the default column; grep for the var name in `*.md` and `*.html` to catch inline references |
| New user-facing web feature | `README.md` (Features list) and `internal/web/templates/help.html` (relevant section) | Add a bullet to the matching feature section; add a paragraph to help if the feature has user-visible behaviour worth explaining |
| New user-facing API endpoint | `README.md` (Features) and `CONSOLIDATED_REFERENCE.md` (API Endpoints) | Bullet + endpoint entry |
| New CLI subcommand | `README.md` (Features / CLI) and `CONSOLIDATED_REFERENCE.md` (CLI Commands) | Add to both lists |
| In-app help text | `internal/web/templates/help.html` | Update the prose and config table; check the handler that sets the data context (`help_handler.go`) exposes any new fields |
| Internal refactor (no user-visible change) | Nothing | Don't add user-facing noise — but do mention internal-only changes in the commit body so the next agent knows the surface didn't change |
| Bug fix in user-visible flow | Mention in commit body | The PR description is the changelog; no separate doc file unless the bug had a documented workaround |
| Change that adds/relaxes a per-user-data mutation handler | `internal/web/*_test.go` (raw-HTTP safety net) | The new guarantee: a non-admin POST against another member's row must produce the right failure status AND leave the row unchanged. See [Security Guarantees](#security-guarantees) |

**Concrete commands to run before commit** when the change touches an env var, the help page, or the README feature list:

```sh
# 1. If you added or renamed an env var, confirm the row exists in both:
grep -n "WFH_.*=" README.md        # adjust prefix; covers all WFH_ env vars
grep -n "WFH_.*=" internal/web/templates/help.html
# If grep misses a var, you forgot to document it.

# 2. If you changed an env-var default, the README and help.html
#    tables must show the new value, not the old one. Grep for
#    the var name and read the line.
grep -A1 "WFH_SETTLEMENT_DAYS" README.md
grep -A1 "WFH_SETTLEMENT_DAYS" internal/web/templates/help.html

# 3. If you added a help-handler field, the template must reference it.
grep -n "WFH" internal/web/templates/help.html | grep -v "<!--"
```

A PR is incomplete if a code change ships without its documentation. The CI / lint gate does not catch this — only the author can.

## Common Pitfalls to Avoid

1. **Forgetting foreign keys**: Always enable with `PRAGMA foreign_keys = ON`
2. **Date format mismatches**: Use `"2006-01-02"` consistently
3. **SQLC null handling**: Use wrapper for bool/int conversions
4. **Duplicate assignments**: Check for existing before creating
5. **Session security**: Always hash tokens before storage
6. **OAuth callback URLs**: Must match exactly with provider
7. **Development mode**: Use `--development` flag for local testing
8. **Holiday checking**: Use engine's holiday checker, not just weekends
9. **Cover rotation**: R2 is independent from R1 original rotation
10. **Static scheduling**: Preserve existing assignments when filling gaps

## Testing Guidelines

### Unit Tests
- Co-located with source files
- Use testify assertions
- Test all error paths
- Mock external dependencies

### Integration Tests
- Test database operations
- Test API endpoints
- Test authentication flows
- Test schedule generation

### Measuring the rota (fairness harness)
- `internal/rota/fairness_harness_test.go` measures how fairly the HAT days are handed out over
  time: a steady team, holidays in the window, a team that grows, one that shrinks, one that
  churns, one where people take leave week by week, and one where a member is away for a month.
  It runs every scenario at nine team sizes (2, 3, 4, 5, 6, 8, 10, 12, 13), because the rota is a
  slot list modulo the team size and the cover rotation is too: a rotation that freezes at one
  size rotates at another. The numbers are pinned in `internal/rota/testdata/fairness_team*.txt`,
  so a change to the rotation algorithm shows up as a diff — and the invariants (the spread inside
  a stretch with a constant roster, the longest run of consecutive duty days, the longest gap
  between two duty days) fail with a sentence saying what got worse.
- Read the report before and after a change: `go test ./internal/rota/ -run TestFairnessReport -v`.
  Accept new numbers deliberately: `go test ./internal/rota/ -run TestFairness -update`.
- The cost side of the same change: `go test ./internal/rota/ -bench . -benchmem`.
- The rota follows the **member** who was on duty, not a slot number in the alphabetical list
  (`r1_rotation_state.last_member_id`, migration `000034`): a roster change must not hand anybody a
  second day in a row, and a cover must not land next to somebody's own day. Both rules are measured
  by the harness.

### Test Data
- Use test database or in-memory SQLite
- Clean up after tests
- Use realistic scenarios

## Deployment Considerations

### Environment Variables
- `SESSION_SECRET` - Required for production
- OAuth provider credentials - Required for production
- `HOLIDAY_URLS` - Optional for holiday support

### Security
- Use HTTPS in production
- Set strong session secrets
- Enable token encryption
- Restrict database file permissions
- Regular backups

### Performance
- SQLite is file-based - consider connection pooling
- Background scheduler runs daily
- Session cleanup runs hourly
- Holiday fetch runs daily

## Future Enhancements

The following features are planned but not yet implemented:
- More OAuth providers (Forgejo and GitLab are wired today via per-provider env vars)
- Token scopes for the API token system (limit read-only vs. admin-only)
- Per-token rate limits (today the limiter is per-IP only)
- Team-specific holiday calendars
- Advanced reporting
- Mobile app integration

## References

- **Documentation Index**: [DOCS_INDEX.md](DOCS_INDEX.md) — start here when you don't know where to look.
- **Main Documentation**: `README.md`
- **Holiday Implementation**: `HOLIDAY_IMPLEMENTATION.md`
- **SQLC Migration**: `SQLC_MIGRATION_GUIDE.md`
- **Auth Setup**: `AUTH_SETUP.md`
- **Consolidated Reference**: `CONSOLIDATED_REFERENCE.md`
