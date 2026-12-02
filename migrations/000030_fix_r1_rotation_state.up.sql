-- r1_rotation_state was created without a primary key (migration
-- 000018), so the "INSERT OR REPLACE" write appended a new row on
-- every call instead of replacing the old one, and the read
-- ("SELECT ... LIMIT 1" with no ORDER BY) always returned the
-- OLDEST row. The R1 anchor was therefore frozen at the first
-- state row ever written instead of advancing with the rota.
--
-- Rebuild the table with the same single-row shape as
-- cover_rotation_state (migration 000017): id INTEGER PRIMARY KEY
-- CHECK (id = 1). The surviving row is the most recently written
-- one (highest rowid), which is the anchor the rota actually ended
-- on. The other rows are duplicates of earlier states and are
-- dropped.
CREATE TABLE r1_rotation_state_new (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    last_date  DATE NOT NULL,
    last_index INTEGER NOT NULL
);

INSERT INTO r1_rotation_state_new (id, last_date, last_index)
SELECT 1, last_date, last_index
FROM r1_rotation_state
WHERE rowid = (SELECT MAX(rowid) FROM r1_rotation_state);

DROP TABLE r1_rotation_state;

ALTER TABLE r1_rotation_state_new RENAME TO r1_rotation_state;
