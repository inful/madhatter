-- Significant dates: the workplace dates people must not miss — the
-- deadline for proposing leave for a given period, the day the office
-- closes for maintenance, the day a conference starts. They live in
-- the database so an admin can add, edit and remove them at runtime
-- without a release.
--
-- date is the occurrence date for a one-shot item and the first
-- occurrence for a yearly one; recurrence is 'none' or 'yearly'.
-- lead_days is NULL when the item uses the global default
-- (SIGNIFICANT_DATES_AHEAD_DAYS).
CREATE TABLE IF NOT EXISTS significant_dates (
    id          TEXT PRIMARY KEY,
    title       TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    date        DATE NOT NULL,
    recurrence  TEXT NOT NULL DEFAULT 'none' CHECK (recurrence IN ('none', 'yearly')),
    lead_days   INTEGER,
    created_by  TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_significant_dates_date ON significant_dates(date);
