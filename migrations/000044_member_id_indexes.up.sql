-- Index the two tables that are looked up by member and were not.
--
-- leave_records and calendar_subscriptions have no index on
-- member_id, while leave_proposals, rota_assignments and wfh_requests
-- all have one. The two queries that filter on member_id read the
-- whole table:
--
--   EXPLAIN QUERY PLAN SELECT * FROM leave_records WHERE member_id = ?;
--   -- SCAN leave_records
--   EXPLAIN QUERY PLAN SELECT * FROM calendar_subscriptions WHERE member_id = ?;
--   -- SCAN calendar_subscriptions
--
-- The tables are small today, so this is a consistency gap rather
-- than a cliff — but they are the two that grow with the team, and
-- they are the only two the rest of the schema treats differently.
CREATE INDEX IF NOT EXISTS idx_leave_records_member ON leave_records(member_id);

CREATE INDEX IF NOT EXISTS idx_calendar_subscriptions_member ON calendar_subscriptions(member_id);
