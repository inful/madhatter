-- The column comes back empty. The notes it held are gone for good:
-- they were free text, and nothing kept a copy.
ALTER TABLE leave_proposals ADD COLUMN note TEXT;
