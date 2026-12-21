-- The indexes the audit found missing.
--
-- Three groups, each with the same reason:
--
-- 1. leave_proposals had no index that leads with start_date. Its two
--    indexes were (status, start_date) and (member_id, start_date), so
--    both list queries -- the requests page (ListLeaveProposalsSince)
--    and the dashboard's "has the team got going yet" check
--    (ListLeaveProposals) planned as a full scan plus a temp sort.
--
-- 2. The housekeeping DELETEs wrap their date column in
--    julianday()/datetime(), which stops SQLite using the plain date
--    index: the predicate becomes "function(column) <= function(?)",
--    and no index on the bare column can serve it. Migration 000031
--    already fixed this for wfh_requests with an expression index on
--    the same expression -- SQLite matches the query's expression
--    against the indexed one. The same fix goes here for the three
--    tables whose DELETEs scan: wfh_co_presence (pruned on every
--    settlement tick, over a table that holds C(n,2) pairs per
--    working day), notification_outbox (purged daily) and sessions
--    (purged every 15 minutes).
--
-- 3. calendar_subscriptions' stale-subscription cleanup ORs two
--    different columns, so neither index alone serves it.
--
-- The pending-swap uniqueness is a separate migration (000038): it is
-- a constraint, not an index for speed.
CREATE INDEX IF NOT EXISTS idx_leave_proposals_start_date
    ON leave_proposals(start_date, created_at);

CREATE INDEX IF NOT EXISTS idx_wfh_co_presence_julian_date
    ON wfh_co_presence(julianday(working_date));

CREATE INDEX IF NOT EXISTS idx_outbox_created_julian
    ON notification_outbox(julianday(created_at));

CREATE INDEX IF NOT EXISTS idx_sessions_expires_julian
    ON sessions(datetime(expires_at));

CREATE INDEX IF NOT EXISTS idx_calendar_subscriptions_last_used
    ON calendar_subscriptions(last_used_at, created_at);
