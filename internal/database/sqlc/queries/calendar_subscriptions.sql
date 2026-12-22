-- name: CreateCalendarSubscription :execresult
INSERT INTO calendar_subscriptions (id, member_id, token)
VALUES (?, ?, ?);

-- name: GetSubscriptionsByMemberID :many
-- The member's subscriptions, oldest first: the caller hands out the
-- first one, so a member who has more than one keeps the same feed
-- from load to load.
SELECT id, member_id, token, created_at, last_used_at, last_used_rota_at, last_used_meetings_at
FROM calendar_subscriptions
WHERE member_id = ?
ORDER BY created_at;

-- name: TouchRotaSubscription :exec
UPDATE calendar_subscriptions
SET last_used_at = CURRENT_TIMESTAMP,
    last_used_rota_at = CURRENT_TIMESTAMP
WHERE token = ?;

-- name: TouchMeetingsSubscription :exec
UPDATE calendar_subscriptions
SET last_used_at = CURRENT_TIMESTAMP,
    last_used_meetings_at = CURRENT_TIMESTAMP
WHERE token = ?;

-- name: DeleteStaleSubscriptions :execresult
-- The timestamps are written by SQLite (CURRENT_TIMESTAMP, so
-- "YYYY-MM-DD HH:MM:SS") while the cutoff arrives as an RFC3339
-- string ("YYYY-MM-DDTHH:MM:SSZ"). Compared as text, the space sorts
-- before the "T", so a row created on the cutoff day reads as older
-- than the cutoff and is deleted a day early. datetime() puts both
-- sides in the same shape.
DELETE FROM calendar_subscriptions
WHERE datetime(last_used_at) < datetime(?)
   OR (last_used_at IS NULL AND datetime(created_at) < datetime(?));

-- name: GetAllSubscriptions :many
SELECT id, member_id, token, created_at, last_used_at, last_used_rota_at, last_used_meetings_at
FROM calendar_subscriptions
ORDER BY last_used_at ASC NULLS FIRST;
