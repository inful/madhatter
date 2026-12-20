-- name: RecordWFHCoPresencePair :execresult
INSERT OR IGNORE INTO wfh_co_presence (co_presence_id, working_date, member_id_a, member_id_b)
VALUES (?, ?, ?, ?);

-- name: PruneCoPresenceOlderThan :execresult
DELETE FROM wfh_co_presence WHERE julianday(working_date) < julianday(?);

-- Whether a day already has its pairs. The backfill writes a day's
-- pairs once; writing them again is a no-op per row, but each no-op
-- is still its own write transaction on the single SQLite writer.
--
-- The julianday() wrapper is the same normalisation the other
-- queries here use: the driver writes a DATE column as an RFC-3339
-- timestamp, so a raw string compare against 'YYYY-MM-DD' never
-- matches.
--
-- name: HasCoPresenceForDate :one
SELECT EXISTS(
    SELECT 1 FROM wfh_co_presence
    WHERE julianday(working_date) = julianday(?)
);

-- name: GetLatestCoPresenceWithCohortA :many
SELECT working_date
FROM wfh_co_presence
WHERE julianday(working_date) >= julianday(?)
  AND julianday(working_date) < julianday(?)
  AND member_id_a = ?
  AND member_id_b IN (?, ?, ?)
ORDER BY julianday(working_date) DESC
LIMIT 1;

-- name: GetLatestCoPresenceWithCohortB :many
SELECT working_date
FROM wfh_co_presence
WHERE julianday(working_date) >= julianday(?)
  AND julianday(working_date) < julianday(?)
  AND member_id_b = ?
  AND member_id_a IN (?, ?, ?)
ORDER BY julianday(working_date) DESC
LIMIT 1;
