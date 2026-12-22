-- name: CreateLeaveProposal :execresult
INSERT INTO leave_proposals (id, member_id, start_date, end_date, leave_type, status, created_by)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: GetLeaveProposal :one
SELECT id, member_id, start_date, end_date, leave_type, status,
       created_by, decided_by, decided_at, denial_reason, created_at
FROM leave_proposals
WHERE id = ?;

-- name: ListLeaveProposalsByStatus :many
SELECT id, member_id, start_date, end_date, leave_type, status,
       created_by, decided_by, decided_at, denial_reason, created_at
FROM leave_proposals
WHERE status = ?
ORDER BY start_date, created_at;

-- Whether any request exists at all. The dashboard's "has the team
-- got going yet" check only needs to know whether there is one, and
-- loading every proposal to find out was a full scan of a table that
-- is never purged.
--
-- name: HasAnyLeaveProposal :one
SELECT EXISTS(SELECT 1 FROM leave_proposals);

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
       created_by, decided_by, decided_at, denial_reason, created_at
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
       created_by, decided_by, decided_at, denial_reason, created_at
FROM leave_proposals
ORDER BY start_date DESC, created_at DESC;

-- The decided requests that have outlived the absence they produced.
--
-- The request history used to be kept for ever: at twenty people
-- filing two requests a year that is forty rows a year, never
-- removed, and the table grew without bound. The absence a request
-- produced is deleted 90 days after it ends, so the request outlived
-- the absence it produced and the two histories disagreed about what
-- "past" meant.
--
-- A request whose leave is still on file is kept: the leave row
-- points at it (source_proposal_id), and deleting the request would
-- leave the absence without its author. A request still waiting for
-- a decision is kept whatever its date -- it is not decided.
--
-- name: DeleteOldDecidedLeaveProposals :execresult
DELETE FROM leave_proposals
WHERE status != 'proposed'
  AND leave_proposals.start_date < ?
  AND leave_proposals.id NOT IN (
      SELECT source_proposal_id FROM leave_records
      WHERE source_proposal_id IS NOT NULL
  );

-- The same list, from a given date on. The requests page grows with
-- the team: at twenty people filing two requests a year that is
-- forty rows a year, never removed. The page shows the recent ones
-- and the older ones are reachable with ?from=.
--
-- name: ListLeaveProposalsSince :many
SELECT id, member_id, start_date, end_date, leave_type, status,
       created_by, decided_by, decided_at, denial_reason, created_at
FROM leave_proposals
WHERE start_date >= @since
ORDER BY start_date DESC, created_at DESC;

-- The member's own requests, whatever became of them. The API's
-- caller sees their own list and nobody else's, so the query asks
-- for the member instead of reading every status and filtering in
-- Go.
--
-- name: ListLeaveProposalsByMember :many
SELECT id, member_id, start_date, end_date, leave_type, status,
       created_by, decided_by, decided_at, denial_reason, created_at
FROM leave_proposals
WHERE member_id = ?
ORDER BY start_date, created_at;
