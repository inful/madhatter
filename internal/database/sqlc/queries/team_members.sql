-- name: AddTeamMember :execresult
INSERT INTO team_members (id, name, email, birthdate)
VALUES (?, ?, ?, ?);

-- name: GetActiveTeamMembers :many
SELECT id, name, email, is_active, is_permanent_wfh, is_exempt_from_assignment,
	   recurring_wfh_monday, recurring_wfh_tuesday, recurring_wfh_wednesday,
	   recurring_wfh_thursday, recurring_wfh_friday, birthdate, created_at
FROM team_members
WHERE is_active = 1
ORDER BY name;

-- name: GetMemberByEmail :one
SELECT id, name, email, is_active, is_permanent_wfh, is_exempt_from_assignment,
	   recurring_wfh_monday, recurring_wfh_tuesday, recurring_wfh_wednesday,
	   recurring_wfh_thursday, recurring_wfh_friday, birthdate, created_at
FROM team_members
WHERE email = ?;

-- name: GetMemberByID :one
SELECT id, name, email, is_active, is_permanent_wfh, is_exempt_from_assignment,
	   recurring_wfh_monday, recurring_wfh_tuesday, recurring_wfh_wednesday,
	   recurring_wfh_thursday, recurring_wfh_friday, birthdate, created_at
FROM team_members
WHERE id = ?;

-- name: GetMemberByToken :one
SELECT tm.id, tm.name, tm.email, tm.is_active, tm.is_permanent_wfh, tm.is_exempt_from_assignment,
	   tm.recurring_wfh_monday, tm.recurring_wfh_tuesday, tm.recurring_wfh_wednesday,
	   tm.recurring_wfh_thursday, tm.recurring_wfh_friday, tm.birthdate, tm.created_at
FROM calendar_subscriptions cs
JOIN team_members tm ON cs.member_id = tm.id
WHERE cs.token = ?;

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

-- name: SetTeamMemberPermanentWFH :exec
UPDATE team_members
SET is_permanent_wfh = ?
WHERE id = ?;

-- name: SetTeamMemberExemptFromAssignment :exec
-- Toggle the seat-cap-picker exemption. Mirrors SetTeamMemberPermanentWFH
-- (also an :exec UPDATE) so the team-member-edit admin form can call
-- both setters side-by-side. The picker reads this flag in step 6.
UPDATE team_members
SET is_exempt_from_assignment = ?
WHERE id = ?;

-- name: SetTeamMemberRecurringWFHDays :exec
UPDATE team_members
SET recurring_wfh_monday = sqlc.arg(recurring_wfh_monday),
	recurring_wfh_tuesday = sqlc.arg(recurring_wfh_tuesday),
	recurring_wfh_wednesday = sqlc.arg(recurring_wfh_wednesday),
	recurring_wfh_thursday = sqlc.arg(recurring_wfh_thursday),
	recurring_wfh_friday = sqlc.arg(recurring_wfh_friday),
	is_permanent_wfh = CASE
		WHEN sqlc.arg(recurring_wfh_monday) = 1
		 AND sqlc.arg(recurring_wfh_tuesday) = 1
		 AND sqlc.arg(recurring_wfh_wednesday) = 1
		 AND sqlc.arg(recurring_wfh_thursday) = 1
		 AND sqlc.arg(recurring_wfh_friday) = 1 THEN 1
		ELSE 0
	END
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
