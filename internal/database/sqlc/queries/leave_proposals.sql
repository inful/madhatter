-- name: CreateLeaveProposal :execresult
INSERT INTO leave_proposals (id, member_id, start_date, end_date, leave_type, status)
VALUES (?, ?, ?, ?, ?, ?);

-- name: GetLeaveProposal :one
SELECT id, member_id, start_date, end_date, leave_type, status,
       decided_by, decided_at, denial_reason, created_at
FROM leave_proposals
WHERE id = ?;

-- name: ListLeaveProposalsByStatus :many
SELECT id, member_id, start_date, end_date, leave_type, status,
       decided_by, decided_at, denial_reason, created_at
FROM leave_proposals
WHERE status = ?
ORDER BY start_date, created_at;

-- The size of the approval queue. The menu badge needs the number,
-- not the rows: loading every proposal to print a count is N times
-- the work for no extra information.
--
-- name: CountLeaveProposalsByStatus :one
SELECT COUNT(*) FROM leave_proposals
WHERE status = ?;

-- The range queries use named parameters on purpose: with positional
-- placeholders the two dates bind to the comparison in the order they
-- appear, which silently swaps "range start" and "range end".
--
-- name: ListLeaveProposalsInRange :many
SELECT id, member_id, start_date, end_date, leave_type, status,
       decided_by, decided_at, denial_reason, created_at
FROM leave_proposals
WHERE start_date <= @end_date AND end_date >= @start_date
  AND status = ?
ORDER BY start_date, created_at;

-- name: TransitionLeaveProposal :execresult
UPDATE leave_proposals
SET status = ?, decided_by = ?, decided_at = ?, denial_reason = ?
WHERE id = ? AND status = ?;

-- name: HasOverlappingLeaveProposal :one
SELECT EXISTS(
    SELECT 1 FROM leave_proposals
    WHERE member_id = @member_id
      AND status = 'proposed'
      AND start_date <= @end_date AND end_date >= @start_date
);

-- Every request, whoever asked and whatever the decision was. The
-- requests page shows them all at once.
--
-- name: ListLeaveProposals :many
SELECT id, member_id, start_date, end_date, leave_type, status,
       decided_by, decided_at, denial_reason, created_at
FROM leave_proposals
ORDER BY start_date DESC, created_at DESC;

-- The same list, from a given date on. The requests page grows with
-- the team: at twenty people filing two requests a year that is
-- forty rows a year, never removed. The page shows the recent ones
-- and the older ones are reachable with ?from=.
--
-- name: ListLeaveProposalsSince :many
SELECT id, member_id, start_date, end_date, leave_type, status,
       decided_by, decided_at, denial_reason, created_at
FROM leave_proposals
WHERE start_date >= @since
ORDER BY start_date DESC, created_at DESC;
