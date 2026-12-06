-- name: CreateAPIToken :execresult
INSERT INTO api_tokens (
    id, user_id, name, token_hash, is_active, expires_at
) VALUES (
    ?, ?, ?, ?, ?, ?
);

-- name: GetAPITokenByHash :one
-- The datetime() wrapper is required: the driver writes expires_at as
-- RFC3339 with an offset ("2026-12-03T22:26:18.118295+01:00") while
-- CURRENT_TIMESTAMP is "2026-12-03 23:31:04". Without normalisation
-- SQLite compares the two as strings, and 'T' > ' ' in ASCII, so an
-- expired token compared as "not expired" and authenticated. Same
-- trap is documented in notification_outbox.sql.
SELECT 
    id, user_id, name, token_hash, is_active, created_at, expires_at, last_used_at
FROM api_tokens
WHERE token_hash = ? AND is_active = 1
    AND (expires_at IS NULL OR datetime(expires_at) > datetime('now'));

-- name: GetAPITokensByUser :many
SELECT 
    id, user_id, name, token_hash, is_active, created_at, expires_at, last_used_at
FROM api_tokens
WHERE user_id = ?
ORDER BY created_at DESC;

-- name: GetAPITokenByID :one
SELECT 
    id, user_id, name, token_hash, is_active, created_at, expires_at, last_used_at
FROM api_tokens
WHERE id = ?;

-- name: UpdateAPITokenLastUsed :execresult
UPDATE api_tokens
SET last_used_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: DeactivateAPIToken :execresult
UPDATE api_tokens
SET is_active = 0
WHERE id = ?;

-- name: DeleteAPIToken :execresult
DELETE FROM api_tokens
WHERE id = ?;

-- name: CleanupExpiredTokens :execresult
-- Same datetime() normalisation as GetAPITokenByHash: with a raw
-- string compare against CURRENT_TIMESTAMP no expired row ever
-- matched, so this delete was a no-op and expired tokens accumulated.
DELETE FROM api_tokens
WHERE expires_at IS NOT NULL AND datetime(expires_at) <= datetime('now');