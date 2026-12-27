-- name: GetCoverRotationState :one
-- Returns the single row of the cover_rotation_state table, or
-- sql.ErrNoRows if no state has been written yet (a fresh database
-- has no row until the first cover is computed).
--
-- The rotation follows the member who covered last: the member list
-- is alphabetical, so a roster change shifts what every slot means.
-- The stored slot is the fallback for an anchor member who has left
-- the team -- the same shape as r1_rotation_state.
SELECT last_date, last_index, last_member_id
FROM cover_rotation_state
WHERE id = 1;

-- name: SeedCoverRotationState :exec
-- Seeds the cover rotation state row. The table is constrained to a
-- single row by the CHECK (id = 1) clause, so the insert is skipped
-- when the row is already there: the anchor is never seeded a second
-- time, and a writer that arrives late cannot reset it.
INSERT OR IGNORE INTO cover_rotation_state (id, last_date, last_index, last_member_id)
VALUES (1, ?, ?, ?);

-- name: UpdateCoverRotationStateIfNotOlder :execresult
-- Moves the cover rotation anchor forward.
--
-- The anchor is the last cover day written, in date order, and it
-- only moves forward. A leave that starts earlier than another is
-- walked after it, and its covers are older days: moving the anchor
-- back to them would make every later day derive from the gap
-- instead of from the day that was really last. R1 has the same
-- rule.
--
-- The guard is in the statement, not in a read followed by a write:
-- two writers could both read the old anchor, both pass a
-- do-not-move-backwards check, and the later write win. One
-- statement cannot interleave with itself.
--
-- julianday() puts the two sides in the same shape: the stored
-- value and the excluded one are written by the same driver, but
-- the comparison must not depend on their exact text.
UPDATE cover_rotation_state
SET last_date = ?, last_index = ?, last_member_id = ?
WHERE id = 1 AND julianday(last_date) <= julianday(?);
