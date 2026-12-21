-- Who filed the absence: leave_records.filed_by and
-- leave_proposals.created_by.
--
-- Every other path that creates a leave record goes through a request
-- that carries its author, and the request history keeps the proposer.
-- The same-day sick-leave path was the exception: it writes the leave
-- row directly, and any authenticated user may file one for any
-- member. Nothing recorded who did it: the absence was real, the rota
-- reassigned its cover, and neither the member nor the admin could
-- tell that a colleague had claimed it.
--
-- leave_records.filed_by holds the user id of the session member who
-- filed the record. It is NULL for the rows written before this
-- migration.
--
-- leave_proposals.created_by holds the user id of the session member
-- who filed the request. It is the same gap on the request side: an
-- admin can file a request for another member, and the request row
-- did not say who did it either.
--
-- SQLite cannot add a foreign key to an existing table with ALTER
-- TABLE, so the columns are added without one and the reference is
-- enforced by the application (the same approach migration 000003
-- took for the tables it rebuilt).
ALTER TABLE leave_records ADD COLUMN filed_by TEXT;

ALTER TABLE leave_proposals ADD COLUMN created_by TEXT;
