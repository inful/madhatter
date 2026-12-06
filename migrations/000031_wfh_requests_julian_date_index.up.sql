-- The WFH queries compare dates through julianday(date) = julianday(?):
-- the driver writes a time.Time as RFC3339 ("2026-12-01T00:00:00Z")
-- while the column holds a plain date, so the comparison has to be
-- numeric. Wrapping the column in a function means the plain index
-- on wfh_requests(date) cannot be used, and every lookup scanned the
-- table.
--
-- An expression index on the same expression can be used: SQLite
-- matches the query's expression against the indexed one.
--
-- The queries keep julianday() rather than switching to a string
-- comparison, because the stored format varies (CURRENT_TIMESTAMP
-- writes "YYYY-MM-DD HH:MM:SS", the driver writes RFC3339) and
-- julianday() normalises both.
CREATE INDEX IF NOT EXISTS idx_wfh_requests_julian_date
    ON wfh_requests(julianday(date));
