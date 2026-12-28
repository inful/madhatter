# Notifications

The Support Rota system notifies team members when something happens
that affects them. Two channels are wired: **email** (SMTP) and
**log** (the server log, which is the default when email is off). The
architecture is designed to be multi-channel-capable: adding Slack,
Microsoft Teams, or an HTTP webhook later is a self-contained addition
to `internal/notify/channels/`.

## What fires when

| Event | Source | Recipient | When it fires |
|---|---|---|---|
| HAT swap requested | swap handler (web **and** API) | target member | After a swap is created |
| HAT swap accepted | swap handler (web **and** API) | requester + target | After a swap is accepted |
| HAT swap rejected | swap handler (web **and** API) | requester | After a swap is rejected |
| HAT swap cancelled | swap handler (web **and** API) | target | After a swap is cancelled by the requester |
| WFH swap requested | wfh swap handler | target member | After a WFH-swap is created (assigned / swap-origin rows only) |
| WFH swap accepted | wfh swap handler | requester + target | After the target accepts a WFH-swap. Both sides also get a WFH state-change email, so an accepted swap sends four emails, not one. |
| WFH swap rejected | wfh swap handler | requester | After the target rejects a WFH-swap |
| WFH swap cancelled | wfh swap handler | target | After the requester cancels a pending WFH-swap |
| WFH request approved | WFH service | requester | After settlement approves the request |
| WFH request denied | WFH service | requester | After settlement denies the request |
| WFH admin-withdrawn | admin handler | requester | After an admin withdraws an approved request |
| WFH admin-set | WFH service | requester | After an admin records that a member worked from home on a day. A range of days is **one** email, not one per day: the message names the first and the last day, and the member's own WFH page lists the days in between. |
| Cover assigned | rota engine | cover member | After a leave is processed and covers are assigned |
| Leave request approved | leave proposal handler | proposer | After an admin approves a leave request |
| Leave request denied | leave proposal handler | proposer | After an admin denies a leave request (the reason is included) |
| New user pending approval | auth handler | every active admin who is a team member | After a new user signs in and waits for approval. The recipient is resolved through `team_members`, so an admin account with no team_members row is never told. |

The HAT-swap events fire from **both** surfaces: the web page and
the REST API (`POST /api/v1/swaps` and its accept / reject / cancel
verbs). A swap made through the API emails the same people a swap
made through the web page does — the API used to be silent, so a
colleague never learned a swap was waiting for them.

WFH self-cancel and self-withdraw are **not** notified — the user took
the action themselves.

Cover assignments emit **one** email per cover member per leave, with
the full date range. Recurring WFH materialization is silent (the user
configured the recurrence deliberately).

## Architecture

```
producer code (web handlers, WFH service, rota engine)
    │
    ▼ calls Notifier (non-blocking, never returns an error)
ChannelNotifier  (writes to outbox, then returns)
    │
    ▼ INSERT INTO notification_outbox
notification_outbox (SQLite)
    │
    ▼ polls every NOTIFY_OUTBOX_POLL_INTERVAL
Worker.Run (background goroutine)
    │
    ▼ dispatches to channel by name
Channel.Send  (SMTP, etc.)
```

Key properties:

- **Producers never block on network I/O.** Writing to the outbox is
  the only work they do; SMTP is the worker's problem.
- **SMTP outages don't lose notifications.** Failed rows are
  rescheduled with exponential backoff up to 1h, retried
  `NOTIFY_OUTBOX_MAX_ATTEMPTS` times, then marked `dead`.
- **One row per (event, recipient, channel).** Per-channel retry
  semantics stay clean and partial fan-out failures don't lose work.
- **A delivered message is not sent twice within one run of the
  server.** When the row cannot be marked as sent (a locked database
  is the usual cause), the worker remembers the delivery and retries
  only the bookkeeping. The memory of that delivery lives in the
  worker's memory, so it does not survive a restart: if the process
  dies between the SMTP accept and the bookkeeping, the row is due
  again when its lease expires and the message goes out a second
  time. The lease delays the duplicate; it does not prevent it.

## Configuration

All configuration is environment-driven. The defaults are tuned for
local development (log-only mode); production must set the email
variables explicitly.

The CLI commands that notify (`support-rota wfh report`) write the
outbox rows themselves; the running server's worker delivers them.
They must therefore run with the **same `NOTIFY_*` environment as the
server**: the channel list decides which rows are written, and a row
written for a channel the server does not have is never delivered — it
goes straight to dead. The CLI prints the channels it wrote for, so a
mismatch is visible in its output, and a configuration it cannot build
at all is a hard failure (exit 1), not a silent "approved".

### Base URL

| Variable | Default | Description |
|---|---|---|
| `NOTIFY_BASE_URL` | `http://localhost:8080` | Used in templates for "view in dashboard" links. May be the internal address. |
| `NOTIFY_PUBLIC_BASE_URL` | _(falls back to `NOTIFY_BASE_URL`)_ | Externally-visible origin used for absolute URLs in emails (one-click unsubscribe links). Should be the public HTTPS host users actually visit. In dev, leave unset to use the same value as `NOTIFY_BASE_URL`. |

### Unsubscribing

Members can opt out of email notifications with a one-click link in
every email body and on the email's `List-Unsubscribe` header
(RFC 8058). Both use the same HMAC-signed token, so the
`SESSION_SECRET` env var (already required at server startup) is
the only signing key in play. The log channel redacts the token
before it writes the body to the server log: a token in the journal
is a working credential for anybody who can read it.

The flow:

1. The renderer mints a per-recipient URL:
   `{NOTIFY_PUBLIC_BASE_URL}/unsubscribe?token={member_id}.{exp}.{hmac}`.
   The token carries its own expiry and is valid for 30 days; after
   that it is rejected even though the signature is still good.
   Revocation happens by either rotating `SESSION_SECRET` or by the
   member re-enabling notifications.
2. The email channel stamps the same URL on
   `List-Unsubscribe: <URL>` and
   `List-Unsubscribe-Post: List-Unsubscribe=One-Click`. Mail
   clients that support RFC 8058 show a one-click "unsubscribe"
   button without opening the link.
   A client that honors the POST sends it to the same URL, with no
   CSRF token and no session — so `/unsubscribe` is the one path the
   CSRF middleware exempts. The HMAC token in the query string is the
   only auth there and there is no session to forge.
   `/unsubscribe/resume` is a state change (it re-enables the
   notifications) and keeps its CSRF protection.
3. The `/unsubscribe` handler verifies the HMAC. A GET renders a
   confirmation page and changes nothing; the write happens on the
   POST, which sets `notification_preferences.email_enabled = 0`
   and renders the "you have been unsubscribed" page. The GET/POST
   split matters: Outlook Safe Links and Gmail's scanner fetch every
   URL in a message before the user clicks it, so a GET that wrote
   unsubscribed the member with no click and no notice — and anyone
   who could read the mail (a shared mailbox, a forwarded message,
   an archive) could do the same.
   The confirmation page's button POSTs to the same path, so the
   member stays in control of the one click.
   Invalid tokens, missing tokens, and tokens for deleted members
   all show the same "link no longer valid" page so attackers can't
   tell signatures from typos.
4. `ChannelNotifier` consults `notification_preferences` on every
   dispatch. A disabled member is silently skipped (no outbox
   row written, no channel call). A transient DB blip on the
   preference read defaults to "enabled" so SMTP hiccups don't
   silently drop notifications.

The confirmation page links to `/unsubscribe/resume` (POST) so a
member who clicked by accident can re-enable without logging in.
The resume endpoint also verifies the token, so it's safe to expose
publicly.

The absence of a `notification_preferences` row is treated as
"enabled" (the default for new members). A single index on
`email_enabled = 0` keeps the disabled-row scan cheap; the common
path (enabled member, no row) stays at one query.

There is no admin override today: the only way to re-enable a
member who lost their token is to delete the
`notification_preferences` row directly in the database, or for
the member to use the resume link from the same email.

### Channel list

| Variable | Default | Description |
|---|---|---|
| `NOTIFY_CHANNELS` | `email` when email is enabled, otherwise `log` | Comma-separated channel names that should receive outbox rows. Two values are supported: `email` (needs `NOTIFY_EMAIL_ENABLED=true`) and `log` (writes the notification to the server log). The list must name at least one channel: with no channel enabled every notification is dropped on the floor, and the server refuses to start with one. |
| `NOTIFY_EMAIL_ENABLED` | `false` | When `true`, the email channel is registered. Required for any email delivery. |

### Email (SMTP)

| Variable | Default | Description |
|---|---|---|
| `NOTIFY_SMTP_HOST` | _(none — required when email enabled)_ | `host:port` of the SMTP server (e.g. `smtp.example.com:587`). |
| `NOTIFY_SMTP_USER` | _(empty)_ | SMTP authentication username. Empty = anonymous relay. |
| `NOTIFY_SMTP_PASSWORD` | _(empty)_ | SMTP authentication password. |
| `NOTIFY_SMTP_FROM` | `MadHatter Rota <noreply@example.com>` | The From: address (display name + email). |
| `NOTIFY_SMTP_IDENTITY` | _(empty)_ | `smtp.PlainAuth` identity, passed **verbatim**. There is no fallback to `NOTIFY_SMTP_USER`: the fallback broke Brevo (every send failed with `535 5.7.8`), so an empty identity is sent as an empty identity. Set it only if your provider asks for one. |

### Outbox worker

| Variable | Default | Description |
|---|---|---|
| `NOTIFY_OUTBOX_POLL_INTERVAL` | `30s` | How often the worker checks for due rows. |
| `NOTIFY_OUTBOX_MAX_ATTEMPTS` | `7` | After this many failures a row is marked `dead`. With the default backoff that is about 31 minutes of retries. |
| `NOTIFY_OUTBOX_BACKOFF_BASE` | `30s` | First retry delay. Subsequent retries double, capped at 1h. |

The worker claims up to four rows per tick and leases them for five
minutes, so a deploy that cancels the drain half-way through a batch
delays the rows it had not sent yet by at most that lease.

### Template overrides

Each event has two templates: a subject and a body. Both are
`text/template` files. Operators can override any of them via env
var pointing at a file path:

| Variable | Template |
|---|---|
| `NOTIFY_SWAP_REQUESTED_TXT_PATH` | swap.requested body |
| `NOTIFY_SWAP_REQUESTED_SUBJECT_TXT_PATH` | swap.requested subject |
| `NOTIFY_SWAP_ACCEPTED_TXT_PATH` | swap.accepted body |
| `NOTIFY_SWAP_ACCEPTED_SUBJECT_TXT_PATH` | swap.accepted subject |
| `NOTIFY_SWAP_REJECTED_TXT_PATH` | swap.rejected body |
| `NOTIFY_SWAP_REJECTED_SUBJECT_TXT_PATH` | swap.rejected subject |
| `NOTIFY_SWAP_CANCELLED_TXT_PATH` | swap.cancelled body |
| `NOTIFY_SWAP_CANCELLED_SUBJECT_TXT_PATH` | swap.cancelled subject |
| `NOTIFY_WFH_STATE_CHANGED_TXT_PATH` | wfh.state_changed body |
| `NOTIFY_WFH_STATE_CHANGED_SUBJECT_TXT_PATH` | wfh.state_changed subject |
| `NOTIFY_COVER_ASSIGNED_TXT_PATH` | cover.assigned body |
| `NOTIFY_COVER_ASSIGNED_SUBJECT_TXT_PATH` | cover.assigned subject |
| `NOTIFY_LEAVE_APPROVED_TXT_PATH` | leave.approved body |
| `NOTIFY_LEAVE_APPROVED_SUBJECT_TXT_PATH` | leave.approved subject |
| `NOTIFY_LEAVE_DENIED_TXT_PATH` | leave.denied body |
| `NOTIFY_LEAVE_DENIED_SUBJECT_TXT_PATH` | leave.denied subject |
| `NOTIFY_USER_PENDING_APPROVAL_TXT_PATH` | user.pending_approval body |
| `NOTIFY_USER_PENDING_APPROVAL_SUBJECT_TXT_PATH` | user.pending_approval subject |

Templates have access to a single data struct with the relevant
fields per event. See `internal/notify/templates/*.tmpl` for the
bundled defaults.

## Operations

### Inspecting the outbox

The `notification_outbox` table is the source of truth for what's
queued and what's been delivered:

```sql
-- Pending rows (waiting to be sent or retried)
SELECT id, event_kind, channel, recipient, subject,
       attempts, last_error, next_attempt_at
FROM notification_outbox
WHERE status = 'pending'
ORDER BY next_attempt_at;

-- Recent failures
SELECT id, event_kind, channel, recipient, attempts, last_error
FROM notification_outbox
WHERE status = 'dead'
ORDER BY created_at DESC
LIMIT 50;

-- Delivery success rate over the last 24h
SELECT status, COUNT(*) AS n
FROM notification_outbox
WHERE created_at > datetime('now', '-1 day')
GROUP BY status;
```

### Recovering from a dead-letter row

Dead rows are kept for inspection for 30 days — the server's daily
cleanup purges delivered **and** dead rows older than that window. A
dead row is never picked up again, so keeping it for ever would only
keep the recipient's address, the rendered body and the live
unsubscribe URL in the table; an SMTP outage turns the whole queue
dead at once, which is exactly when the table must not grow. To retry
one manually:

```sql
UPDATE notification_outbox
SET status = 'pending',
    attempts = 0,
    last_error = NULL,
    next_attempt_at = datetime('now')
WHERE id = '<row-id>';
```

The worker will pick it up on the next tick.

## Adding a new channel

The design is intentionally channel-agnostic. To add Slack, for
example:

1. Add the channel to `internal/notify/channels/<name>/` with a type
   that implements `channels.Channel` (one method: `Send(ctx, msg)`).
2. Add a constructor that takes the channel-specific config.
3. Add a name constant to `internal/notify/doc.go`
   (`ChannelSlack = "slack"`).
4. Register the channel in `buildNotifier` in
   `internal/api/server.go`, gated by a new env var (e.g.
   `NOTIFY_SLACK_ENABLED`).
5. Add an `outbox.channel` value to the schema if it's a new string
   (it's already `TEXT` with no CHECK constraint, so no migration is
   required).
6. Update `Config.Validate` to accept the new channel name.
7. Tests follow the pattern in `internal/notify/channels/email/`.

No producer code changes; producer code only knows the
`notify.Notifier` interface, which is channel-agnostic.

## Code map

| Concern | Location |
|---|---|
| Public `Notifier` interface | `internal/notify/notify.go` |
| Event payloads | `internal/notify/events.go` |
| Config + env loading | `internal/notify/config.go` |
| `text/template` renderer | `internal/notify/renderer.go` |
| Bundled templates | `internal/notify/templates/*.tmpl` |
| Production notifier (outbox writer) | `internal/notify/channel_notifier.go` |
| Outbox worker (drain + retry) | `internal/notify/outbox_worker.go` |
| Email channel | `internal/notify/channels/email/email.go` |
| Log channel (the default when email is off) | `internal/notify/channels/log/log.go` |
| Unsubscribe token utility | `internal/notify/token.go` |
| Per-member preferences | `internal/database/notification_preferences.go` |
| One-click unsubscribe web handler | `internal/web/unsubscribe_handler.go` |
| Outbox schema | `migrations/000013_add_notification_outbox.{up,down}.sql` |
| Per-row unsubscribe URL column | `migrations/000015_add_outbox_unsubscribe_url.{up,down}.sql` |
| Per-member preferences schema | `migrations/000014_add_notification_preferences.{up,down}.sql` |
| Server wiring | `internal/api/server.go` (`buildNotifier`) |
| Shared builder (server + CLI) | `internal/notify/build.go` (`BuildChannelNotifier`) |
