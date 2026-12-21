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

-- The latest day each member was co-present with someone in the
-- cohort, for the whole team in one query.
--
-- The picker scores every candidate against the cohort, and asking
-- per candidate was two queries per candidate, per date, on every
-- settlement tick. This answers the same question for every member at
-- once: the caller looks the candidate up in the map.
--
-- The cohort is padded to three slots (the same fixed placeholder
-- count the per-candidate queries used), so the SQL's placeholder
-- count does not change with the cohort's size, and an empty slot
-- matches no row: no member id is the empty string.
--
-- The last day comes back as a Julian day number, the same number
-- the working_date comparisons use.
--
-- name: GetLatestCoPresenceWithCohortBPerMember :many
SELECT member_id_a AS member_id, CAST(MAX(julianday(working_date)) AS REAL) AS last_day
FROM wfh_co_presence
WHERE julianday(working_date) >= julianday(?)
  AND julianday(working_date) < julianday(?)
  AND member_id_b IN (?, ?, ?)
GROUP BY member_id_a;

-- name: GetLatestCoPresenceWithCohortAPerMember :many
SELECT member_id_b AS member_id, CAST(MAX(julianday(working_date)) AS REAL) AS last_day
FROM wfh_co_presence
WHERE julianday(working_date) >= julianday(?)
  AND julianday(working_date) < julianday(?)
  AND member_id_a IN (?, ?, ?)
GROUP BY member_id_b;
