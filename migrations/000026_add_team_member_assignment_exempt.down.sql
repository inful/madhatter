-- The column is dropped in place. The old script renamed the table
-- and dropped the renamed copy, which rewrote every child's foreign
-- key to the old name and then cascaded: every leave record,
-- assignment, subscription, swap and WFH request was deleted, and
-- the children's foreign keys pointed at a table that no longer
-- existed. The up migration added the column with ALTER TABLE, and
-- SQLite has supported DROP COLUMN since 3.35.

ALTER TABLE team_members DROP COLUMN is_exempt_from_assignment;
