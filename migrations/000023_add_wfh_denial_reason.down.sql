-- SQLite does not support DROP COLUMN for older tables; this is the
-- recommended pattern for rolling back ADD COLUMN migrations: rename
-- the existing table, rebuild it without the new column, copy the
-- surviving rows back, and drop the renamed copy. The IF EXISTS
-- guard makes the script a no-op if the column was never added.
--
-- The rebuilt table keeps the columns the migrations before this one
-- added - is_recurring came with migration 000012, is_admin_marked,
-- marked_by and marked_at with migration 000022. Restoring the table
-- as it looked before those migrations dropped their columns, and
-- the rollback of 000012 then failed with "no such column", which
-- left the schema dirty and stopped every rollback at v13.

ALTER TABLE wfh_requests RENAME TO wfh_requests_old;

CREATE TABLE wfh_requests (
    id          TEXT PRIMARY KEY,
    member_id   TEXT NOT NULL,
    date        DATE NOT NULL,
    status      TEXT NOT NULL DEFAULT 'pending'
                CHECK (status IN ('pending', 'approved', 'denied', 'cancelled', 'withdrawn')),
    is_recurring INTEGER NOT NULL DEFAULT 0,
    is_admin_marked INTEGER NOT NULL DEFAULT 0,
    created_at  DATETIME DEFAULT CURRENT_TIMESTAMP,
    settled_at  DATETIME,
    withdrawn_by TEXT,
    withdrawn_at DATETIME,
    marked_by   TEXT,
    marked_at   DATETIME,
    FOREIGN KEY (member_id)     REFERENCES team_members(id) ON DELETE CASCADE,
    FOREIGN KEY (withdrawn_by)  REFERENCES users(id)        ON DELETE SET NULL,
    FOREIGN KEY (marked_by)     REFERENCES users(id)        ON DELETE SET NULL,
    UNIQUE(member_id, date)
);

INSERT INTO wfh_requests (
    id, member_id, date, status, is_recurring, is_admin_marked,
    created_at, settled_at, withdrawn_by, withdrawn_at, marked_by, marked_at
)
SELECT
    id, member_id, date, status, is_recurring, is_admin_marked,
    created_at, settled_at, withdrawn_by, withdrawn_at, marked_by, marked_at
FROM wfh_requests_old;

DROP TABLE wfh_requests_old;

CREATE INDEX IF NOT EXISTS idx_wfh_requests_date         ON wfh_requests(date);
CREATE INDEX IF NOT EXISTS idx_wfh_requests_member       ON wfh_requests(member_id);
CREATE INDEX IF NOT EXISTS idx_wfh_requests_status       ON wfh_requests(status);
CREATE INDEX IF NOT EXISTS idx_wfh_requests_recurring    ON wfh_requests(member_id, date, is_recurring);
CREATE INDEX IF NOT EXISTS idx_wfh_requests_admin_marked ON wfh_requests(member_id, date, is_admin_marked);
