-- Restore the pre-000030 shape: a keyless table holding every
-- state row ever written. The intermediate state rows are gone (the
-- up migration kept only the newest one), so the down migration
-- restores the single surviving row.
CREATE TABLE r1_rotation_state_old (
    last_date  DATE NOT NULL,
    last_index INTEGER NOT NULL
);

INSERT INTO r1_rotation_state_old (last_date, last_index)
SELECT last_date, last_index FROM r1_rotation_state;

DROP TABLE r1_rotation_state;

ALTER TABLE r1_rotation_state_old RENAME TO r1_rotation_state;
