-- Drop the two member_id indexes.
--
-- They were added in 000044 so leave_records and calendar_subscriptions
-- are looked up by member the way every other table is.
DROP INDEX IF EXISTS idx_leave_records_member;

DROP INDEX IF EXISTS idx_calendar_subscriptions_member;
