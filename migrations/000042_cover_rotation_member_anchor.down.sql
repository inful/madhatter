-- The ReassignCovers checkpoint comes back: the two columns record
-- when the reassign pass last ran, for a human reading the database.
ALTER TABLE cover_rotation_state ADD COLUMN last_reassign_date DATE;
ALTER TABLE cover_rotation_state ADD COLUMN last_reassign_index INTEGER;

-- The R2 rotation goes back to anchoring on a slot. The anchor member
-- is dropped; last_index is the anchor again.
ALTER TABLE cover_rotation_state DROP COLUMN last_member_id;
