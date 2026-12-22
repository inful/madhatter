-- name: CreateHatSwap :execresult
INSERT INTO hat_swaps (
    id,
    requester_assignment_id,
    target_assignment_id,
    requester_member_id,
    target_member_id,
    status
) VALUES (?, ?, ?, ?, ?, 'pending');

-- name: GetHatSwapByID :one
SELECT id, requester_assignment_id, target_assignment_id,
       requester_member_id, target_member_id, status, created_at, updated_at
FROM hat_swaps
WHERE id = ?;

-- name: GetPendingSwapsForMember :many
SELECT id, requester_assignment_id, target_assignment_id,
       requester_member_id, target_member_id, status, created_at, updated_at
FROM hat_swaps
WHERE target_member_id = ? AND status = 'pending'
ORDER BY created_at DESC;

-- name: GetSwapsForMember :many
SELECT id, requester_assignment_id, target_assignment_id,
       requester_member_id, target_member_id, status, created_at, updated_at
FROM hat_swaps
WHERE requester_member_id = ? OR target_member_id = ?
ORDER BY created_at DESC;

-- The same list, from a given date on. The swaps page re-renders a
-- member's whole swap history on every visit, including every
-- rejected and cancelled row, and nothing ever removes those rows.
-- The page shows the recent ones; the older ones are reachable with
-- ?from=.
--
-- A swap waiting for the member to decide is always in the list,
-- whatever its age: it still needs an answer.
--
-- name: GetSwapsForMemberSince :many
-- created_at is written by SQLite (CURRENT_TIMESTAMP, so
-- "YYYY-MM-DD HH:MM:SS") while the ?from= date arrives as an RFC3339
-- string ("YYYY-MM-DDTHH:MM:SSZ"). Compared as text, the space sorts
-- before the "T", so a swap made on the boundary day reads as older
-- than the boundary and drops off the page. datetime() puts both
-- sides in the same shape.
SELECT id, requester_assignment_id, target_assignment_id,
       requester_member_id, target_member_id, status, created_at, updated_at
FROM hat_swaps
WHERE (requester_member_id = ? OR target_member_id = ?)
  AND (datetime(created_at) >= datetime(?) OR (status = 'pending' AND target_member_id = ?))
ORDER BY created_at DESC;

-- name: GetOpenSwapForAssignment :one
SELECT id, requester_assignment_id, target_assignment_id,
       requester_member_id, target_member_id, status, created_at, updated_at
FROM hat_swaps
WHERE (requester_assignment_id = ? OR target_assignment_id = ?)
  AND status = 'pending'
LIMIT 1;

-- name: UpdateHatSwapStatus :execresult
UPDATE hat_swaps
SET status = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ? AND status = 'pending';

-- name: DeleteHatSwap :exec
DELETE FROM hat_swaps
WHERE id = ?;

-- name: CountPendingSwapsForMember :one
SELECT COUNT(*) AS count
FROM hat_swaps
WHERE target_member_id = ? AND status = 'pending';

-- name: GetAcceptedSwaps :many
-- Returns every swap whose status is 'accepted'. Used by the
-- reconcile CLI to walk the historical swap rows whose member_id
-- flips may have been lost (pre-v0.32.5 live-value flip semantics
-- + pre-v0.32.3 cover-scheduler stomping). The reconciliation
-- command then applies the captured pair to each side so the
-- rota_assignments rows match the swap record.
SELECT id, requester_assignment_id, target_assignment_id,
       requester_member_id, target_member_id, status, created_at, updated_at
FROM hat_swaps
WHERE status = 'accepted'
ORDER BY created_at ASC;

-- The accepted swaps touching the given assignments, in one query.
--
-- The dashboard asks for the swap behind an assignment on every
-- swapped day of its window, and each ask was three queries: the
-- swap, then the member names, then the assignment dates. The
-- assignments of the window are known before the walk, so one query
-- answers it for all of them.
--
-- name: GetAcceptedSwapsForAssignments :many
SELECT id, requester_assignment_id, target_assignment_id,
       requester_member_id, target_member_id, status, created_at, updated_at
FROM hat_swaps
WHERE status = 'accepted'
  AND (requester_assignment_id IN (sqlc.slice('requester_ids'))
       OR target_assignment_id IN (sqlc.slice('target_ids')))
ORDER BY updated_at DESC, created_at DESC;

-- name: GetAcceptedSwapsForAssignment :many
-- Every OTHER accepted swap that references the given assignment.
-- The reconcile command uses it to spot a side that a newer swap
-- owns: repairing that side would silently undo the newer swap.
SELECT id, requester_assignment_id, target_assignment_id,
       requester_member_id, target_member_id, status, created_at, updated_at
FROM hat_swaps
WHERE status = 'accepted'
  AND id != ?
  AND (requester_assignment_id = ? OR target_assignment_id = ?);

-- name: WithdrawWFHRequestForSwap :execresult
-- The requester's row in an accepted WFH assignment swap: the row
-- flips to 'withdrawn' and withdrawn_by records the actor.
-- withdrawn_by is a foreign key onto users(id), so it holds the id
-- of the user who accepted the swap. A synthetic 'swap:<id>'
-- marker would fail the constraint.
UPDATE wfh_requests
SET status = 'withdrawn', withdrawn_by = ?, withdrawn_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: CreateApprovedSwapWFHRequest :execresult
-- The target's row in an accepted WFH assignment swap: an approved
-- WFH for the same date, marked origin='swap' so the quota, the
-- dashboard and the calendar can tell it apart from a day the
-- target requested themselves.
INSERT INTO wfh_requests (id, member_id, date, status, is_recurring, settled_at, origin)
VALUES (?, ?, ?, 'approved', 0, ?, 'swap');

-- name: GetMembersByIDs :many
-- The members of a batch of swaps, loaded in one query so the
-- enrichment does not ask the database once per member.
SELECT id, name
FROM team_members
WHERE id IN (sqlc.slice('ids'));

-- name: GetAssignmentsByIDs :many
-- The assignment rows of a batch of swaps, loaded in one query so the
-- enrichment does not ask the database once per assignment.
SELECT id, date
FROM rota_assignments
WHERE id IN (sqlc.slice('ids'));
