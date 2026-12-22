-- name: GetUserByID :one
SELECT * FROM users 
WHERE id = ? 
LIMIT 1;

-- name: GetUserByEmail :one
SELECT * FROM users 
WHERE email = ? 
LIMIT 1;

-- name: GetUserByProvider :one
SELECT * FROM users 
WHERE provider = ? AND provider_id = ? 
LIMIT 1;

-- name: CreateUser :one
-- Inserts a user as pending (is_active = 0). The first-ever
-- user is bootstrapped via CreateUserAsFirstAdmin instead, which
-- sets is_active = 1 atomically.
INSERT INTO users (
    id, email, name, provider, provider_id, is_admin, is_active
) VALUES (
    ?, ?, ?, ?, ?, ?, 0
)
RETURNING *;

-- name: CreateActiveUser :one
-- Inserts an already-active user. Used by test fixtures and the
-- dev-mode seeder; the production OAuth flow goes through
-- CreateUser (pending) and is approved by an admin.
INSERT INTO users (
    id, email, name, provider, provider_id, is_admin, is_active
) VALUES (
    ?, ?, ?, ?, ?, ?, 1
)
RETURNING *;

-- name: CreateUserAsFirstAdmin :one
-- Atomically creates a user and makes them admin only if no admins
-- exist. The first-ever user is bootstrapped active (is_active = 1)
-- so the operator can log in; every subsequent user is pending
-- (is_active = 0) and requires admin approval.
INSERT INTO users (
    id, email, name, provider, provider_id, is_admin, is_active
)
SELECT ?, ?, ?, ?, ?,
    CASE WHEN (SELECT COUNT(*) FROM users WHERE is_admin = 1 AND is_active = 1) = 0 THEN 1 ELSE 0 END,
    CASE WHEN (SELECT COUNT(*) FROM users WHERE is_admin = 1 AND is_active = 1) = 0 THEN 1 ELSE 0 END
RETURNING *;

-- name: UpdateUser :exec
UPDATE users
SET
    name = ?,
    is_admin = ?,
    is_active = ?,
    updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: ListActiveUsers :many
SELECT * FROM users
WHERE is_active = 1
ORDER BY name;

-- name: ListPendingUsers :many
-- Users awaiting admin approval. Excludes admin-deactivated
-- users (those have deactivated_at set).
SELECT * FROM users
WHERE is_active = 0 AND deactivated_at IS NULL
ORDER BY created_at;

-- name: ListDeactivatedUsers :many
SELECT * FROM users
WHERE is_active = 0 AND deactivated_at IS NOT NULL
ORDER BY deactivated_at DESC;

-- name: ListAdminUsers :many
SELECT * FROM users
WHERE is_admin = 1 AND is_active = 1
ORDER BY name;

-- name: CountAdmins :one
SELECT COUNT(*) FROM users
WHERE is_admin = 1 AND is_active = 1;

-- name: CountPendingUsers :one
SELECT COUNT(*) FROM users
WHERE is_active = 0 AND deactivated_at IS NULL;

-- name: ApproveUser :one
-- Activates a pending user. The deactivated_at column stays NULL
-- (it was NULL while pending and is cleared on approve).
UPDATE users
SET is_active = 1, deactivated_at = NULL, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: DeactivateUser :one
-- Admin-initiated deactivation of an active user. Sets
-- deactivated_at; the team page can offer reactivate from this
-- state.
UPDATE users
SET is_active = 0, deactivated_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: DeactivateUserUnlessLastAdmin :one
-- Admin-initiated deactivation that keeps the installation
-- administrable. The guard ("would another admin be left?") and the
-- write are the same statement, so SQLite's single writer serializes
-- them: two admins who deactivate each other at the same time cannot
-- both read "two admins left" and both write. The first statement
-- commits and the second one sees that write, so it is refused.
--
-- The guard only applies to admins: a regular user is always
-- deactivate-able, so the roster can be pruned even when the last
-- admin is the only one left.
UPDATE users
SET is_active = 0, deactivated_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE users.id = ?
  AND (
      COALESCE(users.is_admin, 0) = 0
      OR (SELECT COUNT(*) FROM users AS admins WHERE admins.is_admin = 1 AND admins.is_active = 1) > 1
  )
RETURNING *;

-- name: DemoteUserUnlessLastAdmin :one
-- Admin-initiated demotion that keeps the installation administrable.
-- The guard ("would another admin be left?") and the write are the
-- same statement, so SQLite's single writer serializes them: two
-- admins who demote each other at the same time cannot both read
-- "two admins left" and both write. The first statement commits and
-- the second one sees that write, so it is refused.
--
-- The guard only applies to admins: a regular user is always
-- demotable, so the roster can be pruned even when the last admin
-- is the only one left.
UPDATE users
SET is_admin = 0, updated_at = CURRENT_TIMESTAMP
WHERE users.id = ?
  AND (
      COALESCE(users.is_admin, 0) = 0
      OR (SELECT COUNT(*) FROM users AS admins WHERE admins.is_admin = 1 AND admins.is_active = 1) > 1
  )
RETURNING *;

-- name: ReactivateUser :one
UPDATE users
SET is_active = 1, deactivated_at = NULL, updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING *;

-- name: DeleteUser :exec
DELETE FROM users WHERE id = ?;
-- Every user, whoever decided what. The leave requests page names the
-- admin who decided a request, so it needs the whole list once.
--
-- name: ListUsers :many
SELECT *
FROM users
ORDER BY name;

-- name: MoveAccountToAddress :exec
-- Moves the login account that holds the old address onto the new
-- one. The account and the team member are linked by the address:
-- the session carries the account, so the two must share it.
UPDATE users
SET email = sqlc.arg(new_email), updated_at = CURRENT_TIMESTAMP
WHERE email = sqlc.arg(old_email);
