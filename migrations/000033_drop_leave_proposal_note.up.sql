-- The note is gone. The requester's free text was read by nobody but
-- the admin deciding the request, and the team coordinates better with
-- the dates and the status than with a sentence.
--
-- The notes that were written are dropped with the column: they were
-- free text about holidays, not a record of anything.
ALTER TABLE leave_proposals DROP COLUMN note;
