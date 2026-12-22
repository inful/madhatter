-- name: CreateOutboxEntry :execresult
INSERT INTO notification_outbox (
    id, event_kind, channel, recipient, recipient_name, subject, body, unsubscribe_url
) VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: ClaimDueOutboxEntries :many
-- Claim a batch of due rows by pushing next_attempt_at into the
-- future (a lease), so a row that is still in flight is not handed
-- out again: not by a second worker, and not by the next poll of the
-- same worker when the send takes longer than the poll interval. The
-- previous version was a plain SELECT, so the same row was claimed
-- again while the first send was still running, and a restart
-- between the SMTP accept and MarkOutboxSent re-sent the message.
--
-- The datetime() wrapper normalises the stored ISO-8601 value (which
-- the ncruces/go-sqlite3 driver writes for time.Time arguments) into
-- the same YYYY-MM-DD HH:MM:SS form that datetime('now') returns, so
-- the comparison is meaningful. Without this normalisation SQLite
-- compares strings and 'T' > ' ' lexically, so no row would ever be due.
--
-- The ORDER BY needs the same normalisation: the claim writes the
-- timestamp through datetime('now') and the retry through the driver,
-- and the two forms sort differently as text.
UPDATE notification_outbox
SET next_attempt_at = datetime('now', '+' || @lease_seconds || ' seconds')
WHERE id IN (
    SELECT id FROM notification_outbox
    WHERE status = 'pending'
      AND datetime(next_attempt_at) <= datetime('now')
    ORDER BY datetime(next_attempt_at)
    LIMIT @batch_limit
)
RETURNING id, event_kind, channel, recipient, recipient_name, subject, body, unsubscribe_url,
       attempts, last_error, next_attempt_at, status, created_at, sent_at;

-- name: MarkOutboxSent :execresult
UPDATE notification_outbox
SET status = 'sent', sent_at = CURRENT_TIMESTAMP, last_error = NULL
WHERE id = ?;

-- name: MarkOutboxFailed :execresult
UPDATE notification_outbox
SET attempts = attempts + 1,
    last_error = ?,
    next_attempt_at = ?
WHERE id = ?;

-- name: MarkOutboxDead :execresult
UPDATE notification_outbox
SET status = 'dead', attempts = attempts + 1,
    last_error = ?, next_attempt_at = ?
WHERE id = ?;

-- name: GetOutboxEntry :one
SELECT id, event_kind, channel, recipient, recipient_name, subject, body, unsubscribe_url,
       attempts, last_error, next_attempt_at, status, created_at, sent_at
FROM notification_outbox
WHERE id = ?;

-- name: PurgeSentOutboxEntries :execresult
-- Delivered rows and dead rows both go. A dead row is a delivery that
-- exhausted its attempts: it is never picked up again, so keeping it
-- only keeps the recipient address, the rendered body and the live
-- unsubscribe URL in the table - and an SMTP outage turns the whole
-- queue dead at once, which is exactly when the table must not grow.
-- A pending row is the queue and stays.
DELETE FROM notification_outbox WHERE julianday(created_at) < julianday(?) AND status IN ('sent', 'dead');
