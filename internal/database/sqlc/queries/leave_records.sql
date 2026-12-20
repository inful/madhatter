-- name: CreateLeaveRecord :execresult
INSERT INTO leave_records (id, member_id, start_date, end_date, status, leave_type, source_proposal_id)
VALUES (?, ?, ?, ?, 'pending', ?, ?);

-- name: GetLeaveByDate :many
SELECT id, member_id, start_date, end_date, cover_member_id, status, leave_type, source_proposal_id, created_at
FROM leave_records
WHERE ? >= start_date AND ? <= end_date AND status != 'completed';

-- name: UpdateLeaveStatus :exec
UPDATE leave_records
SET status = ?
WHERE id = ?;

-- name: GetLeaveByID :one
SELECT id, member_id, start_date, end_date, cover_member_id, status, leave_type, source_proposal_id, created_at
FROM leave_records
WHERE id = ?;

-- name: GetLeaveRecords :many
SELECT id, member_id, start_date, end_date, cover_member_id, status, leave_type, source_proposal_id, created_at
FROM leave_records
WHERE (status = ? OR ? = '')
ORDER BY start_date DESC;

-- name: UpdateLeaveRecord :exec
UPDATE leave_records
SET member_id = ?, start_date = ?, end_date = ?, status = ?, leave_type = ?
WHERE id = ?;

-- name: DeleteLeaveRecord :exec
DELETE FROM leave_records
WHERE id = ?;

-- name: DeleteExpiredLeaveRecords :exec
DELETE FROM leave_records
WHERE end_date < ?;

-- The range queries use named parameters on purpose: with positional
-- placeholders the two dates bind to the comparison in the order they
-- appear, which silently swaps "range start" and "range end".
--
-- name: GetLeaveRecordsInRange :many
SELECT id, member_id, start_date, end_date, cover_member_id, status, leave_type, source_proposal_id, created_at
FROM leave_records
WHERE start_date <= @end_date AND end_date >= @start_date
  AND status != 'completed'
ORDER BY start_date;

-- name: HasOverlappingLeave :one
SELECT EXISTS(
    SELECT 1 FROM leave_records
    WHERE member_id = @member_id
      AND status != 'completed'
      AND start_date <= @end_date AND end_date >= @start_date
);

-- The same check, ignoring one row. The edit path moves a leave
-- that already exists: without the exclusion the row would overlap
-- itself and every edit would be refused.
--
-- name: HasOverlappingLeaveExcluding :one
SELECT EXISTS(
    SELECT 1 FROM leave_records
    WHERE member_id = @member_id
      AND id != @exclude_id
      AND status != 'completed'
      AND start_date <= @end_date AND end_date >= @start_date
);

-- name: CompleteEndedLeaveRecords :exec
UPDATE leave_records
SET status = ?
WHERE end_date < ? AND status != 'completed';
