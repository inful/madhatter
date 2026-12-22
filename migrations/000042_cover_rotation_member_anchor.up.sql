-- The R2 cover rotation follows the member who covered last, not the
-- slot they held. The member list is alphabetical, so a roster change
-- shifts what every slot means: a slot anchor hands the day after a
-- colleague joins back to the person who was on duty the day before.
-- The row keeps last_index as the fallback for an anchor member who
-- has left the team -- the same shape as r1_rotation_state.
ALTER TABLE cover_rotation_state ADD COLUMN last_member_id TEXT;

-- The ReassignCovers checkpoint was written for every cover day and
-- read by nothing: the algorithm keeps its own in-memory cursor, and
-- the row was only ever "for debugging". It never worked on a fresh
-- database either -- the INSERT OR IGNORE that created it broke the
-- NOT NULL rule on last_date and the error was swallowed, so the
-- following UPDATE matched no row. The columns go with the write.
ALTER TABLE cover_rotation_state DROP COLUMN last_reassign_date;
ALTER TABLE cover_rotation_state DROP COLUMN last_reassign_index;
