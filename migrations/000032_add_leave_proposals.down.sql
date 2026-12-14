-- Drop the referencing column before the table: leave_records points at
-- leave_proposals, so the column has to go first.
ALTER TABLE leave_records DROP COLUMN source_proposal_id;
DROP TABLE IF EXISTS leave_proposals;
