-- name: GetR1RotationState :one
-- Returns the R1 (original-HAT) rotation state, or sql.ErrNoRows
-- if no R1 assignment has been written yet. The R1 rotation is
-- kept in its own table (r1_rotation_state) so its write rules
-- (only advance on successful assignment write) don't collide
-- with the cover rotation's write rules (advance on every
-- computation).
--
-- The table is constrained to a single row (id = 1), so this
-- either returns that row or no rows at all. The WHERE clause is
-- not optional: without it SQLite would scan the table and return
-- an arbitrary row.
SELECT last_date, last_index, last_member_id
FROM r1_rotation_state
WHERE id = 1;

-- name: SeedR1RotationState :exec
-- Seeds the R1 rotation state row. The table holds at most one row
-- (CHECK (id = 1)), so the insert is skipped when the row is
-- already there: the anchor is never seeded a second time, and a
-- writer that arrives late cannot reset it.
INSERT OR IGNORE INTO r1_rotation_state (id, last_date, last_index, last_member_id)
VALUES (1, ?, ?, ?);

-- name: UpdateR1RotationStateIfNotOlder :execresult
-- Moves the R1 rotation anchor forward.
--
-- The anchor is the last day written, in date order, and it only
-- moves forward. A day filled in afterwards (a gap in the middle of
-- the schedule, left by a member who was deleted) is older than the
-- anchor: moving the anchor back to it would make every later day
-- derive from the gap instead of from the day that was really last.
--
-- The guard is in the statement, not in a read followed by a write.
-- Two requests that both generate a day could both read the old
-- anchor, both pass a do-not-move-backwards check, and the later
-- write win: the anchor would end up on an earlier day than the one
-- that was really written last, and every day after it would derive
-- from the wrong day. One statement cannot interleave with itself.
--
-- julianday() puts the two sides in the same shape: the stored
-- value and the excluded one are written by the same driver, but
-- the comparison must not depend on their exact text.
UPDATE r1_rotation_state
SET last_date = ?, last_index = ?, last_member_id = ?
WHERE id = 1 AND julianday(last_date) <= julianday(?);
