-- Significant dates: the workplace dates people must not miss. The
-- admin page lists every item; the pages ask for the visible ones
-- and the calendar feed asks for the ones inside its window.
--
-- name: ListSignificantDates :many
SELECT id, title, description, date, recurrence, lead_days, created_by, created_at
FROM significant_dates
ORDER BY date, created_at;

-- name: CreateSignificantDate :exec
INSERT INTO significant_dates (id, title, description, date, recurrence, lead_days, created_by, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateSignificantDate :exec
UPDATE significant_dates
SET title = ?, description = ?, date = ?, recurrence = ?, lead_days = ?, created_by = ?
WHERE id = ?;

-- name: DeleteSignificantDate :exec
DELETE FROM significant_dates WHERE id = ?;
