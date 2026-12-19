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

-- name: UpsertR1RotationState :exec
-- Writes the R1 rotation state. The table holds at most one
-- row (CHECK (id = 1)), so this either inserts the first row or
-- updates the existing one. R1 is keyed by the (date, index, member)
-- of the most recently written original assignment: the member is what
-- the rotation follows, the index is the fallback for an anchor member
-- who has left the team.
INSERT INTO r1_rotation_state (id, last_date, last_index, last_member_id)
VALUES (1, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET
    last_date = excluded.last_date,
    last_index = excluded.last_index,
    last_member_id = excluded.last_member_id;
