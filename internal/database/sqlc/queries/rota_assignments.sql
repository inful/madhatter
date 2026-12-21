-- name: CreateRotaAssignment :execresult
INSERT INTO rota_assignments (id, date, member_id, is_cover, original_assignment_id)
VALUES (?, ?, ?, ?, ?);

-- The rota's history: has it been running for longer than the
-- onboarding window? One row is enough -- the onboarding card only
-- asks whether the table is empty, and loading every row of the
-- retention window to answer that was a full scan on every dashboard
-- load.
--
-- name: HasAnyAssignmentBefore :one
SELECT EXISTS(
    SELECT 1 FROM rota_assignments
    WHERE date <= ?
);

-- name: GetAssignmentsByDate :many
SELECT ra.id, ra.date, ra.member_id, ra.is_cover, ra.original_assignment_id, ra.is_swapped, tm.name AS member_name, tm.email AS member_email
FROM rota_assignments ra
JOIN team_members tm ON ra.member_id = tm.id
WHERE ra.date = ?;

-- The window bounds are compared with julianday(), not as strings: the
-- driver encodes the DATE column as RFC3339 ("2027-01-19T00:00:00Z")
-- while date('now', ...) yields "2027-01-19", so a plain string compare
-- dropped the last day of the window.
--
-- name: GetUpcomingAssignments :many
SELECT id, date, member_id, is_cover, original_assignment_id, is_swapped
FROM rota_assignments
WHERE member_id = ?
  AND julianday(date) >= julianday(date('now'))
  AND julianday(date) <= julianday(date('now', '+' || ? || ' days'))
ORDER BY date;

-- name: GetAssignmentsByDateRange :many
SELECT ra.id, ra.date, ra.member_id, ra.is_cover, ra.original_assignment_id, ra.is_swapped, tm.name AS member_name, tm.email AS member_email
FROM rota_assignments ra
JOIN team_members tm ON ra.member_id = tm.id
WHERE ra.date >= ? AND ra.date <= ?
ORDER BY ra.date;

-- name: DeleteRotaAssignment :exec
DELETE FROM rota_assignments
WHERE id = ?;

-- name: GetAssignmentByID :one
SELECT id, date, member_id, is_cover, original_assignment_id, is_swapped
FROM rota_assignments
WHERE id = ?;

-- name: GetLatestAssignmentDate :one
SELECT MAX(date) AS max_date
FROM rota_assignments;

-- name: DeleteAssignmentsByDateRange :exec
DELETE FROM rota_assignments
WHERE date >= ? AND date <= ?;

-- name: UpdateAssignmentMember :exec
UPDATE rota_assignments
SET member_id = ?
WHERE id = ?;

-- name: GetFutureAssignmentsForMember :many
SELECT ra.id, ra.date, ra.member_id, ra.is_cover, ra.original_assignment_id, ra.is_swapped,
       tm.name AS member_name, tm.email AS member_email
FROM rota_assignments ra
JOIN team_members tm ON ra.member_id = tm.id
WHERE ra.member_id = ? AND ra.date >= date('now')
ORDER BY ra.date;

-- name: GetFutureAssignments :many
SELECT ra.id, ra.date, ra.member_id, ra.is_cover, ra.original_assignment_id, ra.is_swapped,
       tm.name AS member_name, tm.email AS member_email
FROM rota_assignments ra
JOIN team_members tm ON ra.member_id = tm.id
WHERE ra.date >= date('now')
ORDER BY ra.date;

-- name: MarkAssignmentSwapped :exec
UPDATE rota_assignments
SET is_swapped = 1
WHERE id = ?;

-- name: GetCoveredOriginalIDsInRange :many
SELECT DISTINCT original_assignment_id AS original_id
FROM rota_assignments
WHERE is_cover = 1
  AND original_assignment_id IS NOT NULL
  AND date >= ?
  AND date <= ?;