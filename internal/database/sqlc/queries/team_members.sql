-- name: AddTeamMember :execresult
INSERT INTO team_members (id, name, email, birthdate)
VALUES (?, ?, ?, ?);

-- name: GetActiveTeamMembers :many
SELECT id, name, email, is_active, is_exempt_from_assignment,
	   recurring_wfh_monday, recurring_wfh_tuesday, recurring_wfh_wednesday,
	   recurring_wfh_thursday, recurring_wfh_friday, birthdate, created_at
FROM team_members
WHERE is_active = 1
ORDER BY name;

-- name: GetAllTeamMembers :many
SELECT id, name, email, is_active, is_exempt_from_assignment,
	   recurring_wfh_monday, recurring_wfh_tuesday, recurring_wfh_wednesday,
	   recurring_wfh_thursday, recurring_wfh_friday, birthdate, created_at
FROM team_members
ORDER BY name;

-- name: GetMemberByEmail :one
SELECT id, name, email, is_active, is_exempt_from_assignment,
	   recurring_wfh_monday, recurring_wfh_tuesday, recurring_wfh_wednesday,
	   recurring_wfh_thursday, recurring_wfh_friday, birthdate, created_at
FROM team_members
WHERE email = ?;

-- name: GetMemberByID :one
SELECT id, name, email, is_active, is_exempt_from_assignment,
	   recurring_wfh_monday, recurring_wfh_tuesday, recurring_wfh_wednesday,
	   recurring_wfh_thursday, recurring_wfh_friday, birthdate, created_at
FROM team_members
WHERE id = ?;

-- name: GetMemberByToken :one
-- The member the calendar subscription token belongs to.
--
-- An active member only: the token is the only authentication the
-- feed has, so a deactivated member's feed would keep serving the
-- whole team's rota to somebody the app has already switched off.
-- Deleting the member took the subscription with it (ON DELETE
-- CASCADE); deactivating it did not, and the feed stayed alive.
SELECT tm.id, tm.name, tm.email, tm.is_active, tm.is_exempt_from_assignment,
	   tm.recurring_wfh_monday, tm.recurring_wfh_tuesday, tm.recurring_wfh_wednesday,
	   tm.recurring_wfh_thursday, tm.recurring_wfh_friday, tm.birthdate, tm.created_at
FROM calendar_subscriptions cs
JOIN team_members tm ON cs.member_id = tm.id
WHERE cs.token = ?
  AND tm.is_active = 1;

-- name: GetActiveMembersWithBirthdates :many
SELECT id, name, email, birthdate
FROM team_members
WHERE is_active = 1
  AND birthdate IS NOT NULL
ORDER BY name;

-- name: DeactivateTeamMember :exec
UPDATE team_members
SET is_active = 0
WHERE id = ?;

-- name: ActivateTeamMember :exec
UPDATE team_members
SET is_active = 1
WHERE id = ?;

-- name: UpdateTeamMember :exec
UPDATE team_members
SET name = ?, email = ?, birthdate = ?
WHERE id = ?;

-- name: SetTeamMemberExemptFromAssignment :exec
-- Toggle the seat-cap-picker exemption. An :exec UPDATE, like the
-- recurring-days setter next to it. The picker reads this flag in
-- step 6.
UPDATE team_members
SET is_exempt_from_assignment = ?
WHERE id = ?;

-- The permanent-WFH flag is not stored: it is what "all five weekdays
-- are recurring WFH days" means, and the model reads it from the days.
-- The column it used to live in was kept in step by a CASE here and
-- never read.
--
-- name: SetTeamMemberRecurringWFHDays :exec
UPDATE team_members
SET recurring_wfh_monday = sqlc.arg(recurring_wfh_monday),
	recurring_wfh_tuesday = sqlc.arg(recurring_wfh_tuesday),
	recurring_wfh_wednesday = sqlc.arg(recurring_wfh_wednesday),
	recurring_wfh_thursday = sqlc.arg(recurring_wfh_thursday),
	recurring_wfh_friday = sqlc.arg(recurring_wfh_friday)
WHERE id = sqlc.arg(id);

-- name: DeleteTeamMember :exec
DELETE FROM team_members
WHERE id = ?;

-- name: GetUpcomingBirthdays :many
-- Birthday probe for the dashboard banner (#60). Returns every
-- active member whose birthdate is set. The Go wrapper
-- (db.GetUpcomingBirthdays) applies the 7-day window and the
-- year-wrap math in Go rather than as a SQL CASE expression,
-- where the wrap math (Dec 28 + 7 days must include early-
-- January birthdays) is harder to read and harder to test.
SELECT tm.id, tm.name, tm.email, tm.birthdate
FROM team_members tm
WHERE tm.is_active = 1
  AND tm.birthdate IS NOT NULL
ORDER BY tm.id;

-- name: AddPendingTeamMember :execresult
-- A sign-up that is waiting for an admin's approval. The member row
-- exists so the admin sees the person on the team page, but it is
-- not active: an unapproved member must never reach the rota, the
-- presence snapshot or a calendar feed.
INSERT INTO team_members (id, name, email, is_active)
VALUES (?, ?, ?, 0);

-- name: GetActiveMembersByName :many
-- The active members whose display name matches. The sign-in path
-- uses it to find the colleague the admin already added under
-- another address: the identity provider's address and the address
-- on file can differ, and the person is one person either way.
SELECT id, name, email, is_active, is_exempt_from_assignment,
	   recurring_wfh_monday, recurring_wfh_tuesday, recurring_wfh_wednesday,
	   recurring_wfh_thursday, recurring_wfh_friday, birthdate, created_at
FROM team_members
WHERE name = ? COLLATE NOCASE
  AND is_active = 1
ORDER BY name;
