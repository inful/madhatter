-- name: DenyWFHRequest :execresult
UPDATE wfh_requests SET status = 'denied', settled_at = ?, denial_reason = ? WHERE id = ?;
-- Mark a request as denied and record the human-readable reason in
-- wfh_requests.denial_reason. The reason rides the same row to
-- the dashboard, the WFH list page, the admin manage page, and
-- the email notification so the user is never left guessing why their
-- request was rejected.
-- name: CreateWFHRequest :execresult
INSERT INTO wfh_requests (id, member_id, date, status)
VALUES (?, ?, ?, 'pending');

-- name: MarkAdminWFH :execresult
INSERT INTO wfh_requests (id, member_id, date, status, is_admin_marked, marked_by, marked_at)
VALUES (?, ?, ?, 'approved', 1, ?, ?);

-- name: IsAdminMarkedWFH :one
SELECT is_admin_marked
FROM wfh_requests
WHERE member_id = ? AND julianday(date) = julianday(?);

-- name: GetUpcomingWFHForMember :many
-- The column order matches the table, so sqlc returns the shared
-- WfhRequest model instead of a row type per query.
SELECT id, member_id, date, status, is_recurring, is_admin_marked, origin, created_at, settled_at, withdrawn_by, withdrawn_at, marked_by, marked_at, denial_reason
FROM wfh_requests
WHERE member_id = ?
  AND date >= date('now')
  AND date <= date('now', '+' || ? || ' days')
  AND status = 'approved'
ORDER BY date;

-- name: CreateApprovedRecurringWFHRequest :execresult
INSERT INTO wfh_requests (id, member_id, date, status, is_recurring, settled_at, origin)
VALUES (?, ?, ?, 'approved', 1, ?, 'recurring');

-- name: CreateApprovedAssignedWFHRequest :execresult
INSERT INTO wfh_requests (id, member_id, date, status, is_recurring, settled_at, origin)
VALUES (?, ?, ?, 'approved', 0, ?, 'assigned');

-- name: GetWFHRequestByMemberAndDate :one
-- The column order matches the table, so sqlc returns the shared
-- WfhRequest model instead of a row type per query.
SELECT id, member_id, date, status, is_recurring, is_admin_marked, origin, created_at, settled_at, withdrawn_by, withdrawn_at, marked_by, marked_at, denial_reason
FROM wfh_requests
WHERE member_id = ? AND julianday(date) = julianday(?);

-- name: GetWFHRequestByID :one
-- The column order matches the table, so sqlc returns the shared
-- WfhRequest model instead of a row type per query.
SELECT id, member_id, date, status, is_recurring, is_admin_marked, origin, created_at, settled_at, withdrawn_by, withdrawn_at, marked_by, marked_at, denial_reason
FROM wfh_requests
WHERE id = ?;

-- name: GetWFHRequestsByDate :many
-- The column order matches the table, so sqlc returns the shared
-- WfhRequest model instead of a row type per query.
SELECT id, member_id, date, status, is_recurring, is_admin_marked, origin, created_at, settled_at, withdrawn_by, withdrawn_at, marked_by, marked_at, denial_reason
FROM wfh_requests
WHERE julianday(date) = julianday(?)
ORDER BY created_at ASC;

-- name: GetWFHRequestsByDateAndStatus :many
-- The column order matches the table, so sqlc returns the shared
-- WfhRequest model instead of a row type per query.
SELECT id, member_id, date, status, is_recurring, is_admin_marked, origin, created_at, settled_at, withdrawn_by, withdrawn_at, marked_by, marked_at, denial_reason
FROM wfh_requests
WHERE julianday(date) = julianday(?) AND status = ?
ORDER BY created_at ASC;

-- name: GetWFHRequestsByMember :many
-- The column order matches the table, so sqlc returns the shared
-- WfhRequest model instead of a row type per query.
SELECT id, member_id, date, status, is_recurring, is_admin_marked, origin, created_at, settled_at, withdrawn_by, withdrawn_at, marked_by, marked_at, denial_reason
FROM wfh_requests
WHERE member_id = ?
ORDER BY date DESC;

-- name: GetApprovedWFHRequestsInRange :many
-- The column order matches the table, so sqlc returns the shared
-- WfhRequest model instead of a row type per query.
SELECT id, member_id, date, status, is_recurring, is_admin_marked, origin, created_at, settled_at, withdrawn_by, withdrawn_at, marked_by, marked_at, denial_reason
FROM wfh_requests
WHERE status = 'approved'
  AND julianday(date) >= julianday(@start_date)
  AND julianday(date) <= julianday(@end_date)
ORDER BY date ASC;

-- The approved WFH rows for one date, most recently settled first.
-- The leave approval path uses this order to free the newest grant
-- first when a day dips below the on-site floor.
--
-- The rows an admin set are left out: a correction the system undoes
-- on the next leave approval is not a correction.
--
-- name: GetApprovedWFHRequestsByDateOrderedBySettled :many
-- The column order matches the table, so sqlc returns the shared
-- WfhRequest model instead of a row type per query.
SELECT id, member_id, date, status, is_recurring, is_admin_marked, origin, created_at, settled_at, withdrawn_by, withdrawn_at, marked_by, marked_at, denial_reason
FROM wfh_requests
WHERE status = ? AND julianday(date) = julianday(?) AND is_admin_marked = 0
ORDER BY settled_at DESC;

-- name: GetWFHRequestsVoluntaryInPeriod :many
-- The column order matches the table, so sqlc returns the shared
-- WfhRequest model instead of a row type per query.
SELECT id, member_id, date, status, is_recurring, is_admin_marked, origin, created_at, settled_at, withdrawn_by, withdrawn_at, marked_by, marked_at, denial_reason
FROM wfh_requests
WHERE member_id = ?
  AND julianday(date) >= julianday(?)
  AND julianday(date) <= julianday(?)
  AND status IN ('pending', 'approved')
  AND origin != 'assigned'
ORDER BY date ASC;

-- How many voluntary days each member has used in the period, in one
-- query. The settlement's priority sort needs this count for every
-- pending request; asking per member was one query per request.
--
-- name: CountVoluntaryWFHDaysByMemberInPeriod :many
SELECT member_id, COUNT(*) AS used_days
FROM wfh_requests
WHERE julianday(date) >= julianday(?)
  AND julianday(date) <= julianday(?)
  AND status IN ('pending', 'approved')
  AND origin != 'assigned'
GROUP BY member_id;

-- name: GetWFHRequestsByMemberAndPeriod :many
-- The column order matches the table, so sqlc returns the shared
-- WfhRequest model instead of a row type per query.
SELECT id, member_id, date, status, is_recurring, is_admin_marked, origin, created_at, settled_at, withdrawn_by, withdrawn_at, marked_by, marked_at, denial_reason
FROM wfh_requests
WHERE member_id = ?
  AND julianday(date) >= julianday(?)
  AND julianday(date) <= julianday(?)
  AND status IN ('pending', 'approved')
ORDER BY date ASC;

-- name: GetPendingWFHRequestsForSettlement :many
-- The column order matches the table, so sqlc returns the shared
-- WfhRequest model instead of a row type per query.
SELECT id, member_id, date, status, is_recurring, is_admin_marked, origin, created_at, settled_at, withdrawn_by, withdrawn_at, marked_by, marked_at, denial_reason
FROM wfh_requests
WHERE status = 'pending'
  AND is_recurring = 0
  AND julianday(date) <= julianday(?)
ORDER BY date ASC, created_at ASC;

-- Whether any WFH request exists at all. The dashboard's "has the
-- team got going yet" check only needs to know whether there is one.
--
-- name: HasAnyWFHRequest :one
SELECT EXISTS(SELECT 1 FROM wfh_requests);

-- name: GetAllWFHRequests :many
-- The column order matches the table, so sqlc returns the shared
-- WfhRequest model instead of a row type per query.
SELECT id, member_id, date, status, is_recurring, is_admin_marked, origin, created_at, settled_at, withdrawn_by, withdrawn_at, marked_by, marked_at, denial_reason
FROM wfh_requests
ORDER BY date DESC, created_at DESC;

-- name: UpdateWFHRequestStatus :execresult
UPDATE wfh_requests
SET status = ?, settled_at = ?
WHERE id = ?;

-- name: ResurrectWFHRequest :execresult
UPDATE wfh_requests
SET status = 'pending',
    settled_at = NULL,
    withdrawn_by = NULL,
    withdrawn_at = NULL,
    is_recurring = 0
WHERE id = ?
  AND (
    status = 'cancelled'
    OR (status = 'withdrawn' AND withdrawn_by IS NULL)
  );

-- name: UpdateWFHRequestWithdrawn :execresult
UPDATE wfh_requests
SET status = 'withdrawn', withdrawn_by = ?, withdrawn_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: CountApprovedWFHByDate :one
SELECT COUNT(*) AS count
FROM wfh_requests
WHERE julianday(date) = julianday(?) AND status = 'approved';

-- name: CountWFHRequestsBefore :one
SELECT COUNT(*) AS count
FROM wfh_requests
WHERE julianday(date) < julianday(?);

-- name: PurgeWFHRequestsBefore :execresult
DELETE FROM wfh_requests WHERE julianday(date) < julianday(?);

-- name: GetWFHRequestsByDateRange :many
-- The requests whose date falls in the range. The dashboard needs the
-- whole window at once; asking for one date at a time meant two
-- queries per day of the matrix.
-- The column order matches the table, so sqlc returns the shared
-- WfhRequest model instead of a row type per query.
SELECT id, member_id, date, status, is_recurring, is_admin_marked, origin, created_at, settled_at, withdrawn_by, withdrawn_at, marked_by, marked_at, denial_reason
FROM wfh_requests
WHERE julianday(date) >= julianday(?) AND julianday(date) <= julianday(?)
ORDER BY created_at ASC;


-- The admin set path: resurrect a row that is in any state to an
-- approved, admin-marked row. The admin is recording reality, so the
-- row becomes the member's own WFH day again: origin is reset to
-- 'ad_hoc' so it counts towards their quota. is_recurring is left
-- alone, so a recurring row stays a recurring row.
-- name: SetAdminWFHForDate :execresult
UPDATE wfh_requests
SET status = 'approved',
    settled_at = ?,
    withdrawn_by = NULL,
    withdrawn_at = NULL,
    is_admin_marked = 1,
    marked_by = ?,
    marked_at = ?,
    origin = 'ad_hoc'
WHERE id = ?;

-- The admin clear path: withdraw the row whatever state it is in.
-- Unlike the ordinary withdraw, this clears a dead row too (withdrawn,
-- denied, pending) and a picker-assigned one, so an admin can undo
-- any WFH day without opening the database.
-- name: ClearAdminWFHForDate :execresult
UPDATE wfh_requests
SET status = 'withdrawn', withdrawn_by = ?, withdrawn_at = CURRENT_TIMESTAMP
WHERE id = ?;
