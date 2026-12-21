-- One pending swap per assigned WFH row, enforced by the database.
--
-- The rule was enforced only in the handler: the swap form checked
-- for an existing pending swap for the row before inserting. Two
-- concurrent submissions -- a double-click, a retry, two tabs -- both
-- passed the check and both inserted, leaving two pending swaps for
-- one row. The second acceptance then failed only incidentally, on the
-- UNIQUE(member_id, date) of the target's WFH row, and one swap stayed
-- pending for ever while the target's inbox showed a request for a day
-- they already owned.
--
-- A partial unique index expresses the rule directly: only the
-- pending rows are constrained, so a member can open a new swap after
-- the previous one was accepted, rejected or cancelled. SQLite
-- supports partial indexes.
CREATE UNIQUE INDEX IF NOT EXISTS idx_wfh_assignment_swaps_one_pending
    ON wfh_assignment_swaps(requester_wfh_request_id)
    WHERE status = 'pending';
