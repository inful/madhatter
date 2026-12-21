-- SQLite can drop a column outright (3.35 and later).
ALTER TABLE leave_records DROP COLUMN filed_by;

ALTER TABLE leave_proposals DROP COLUMN created_by;
