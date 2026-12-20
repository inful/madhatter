-- Add ON DELETE CASCADE to foreign keys in related tables
-- SQLite requires recreating tables to modify foreign keys.
--
-- The rota_assignments rebuild copies the rows into a staging table
-- first and copies them back after the new table exists. Copying
-- straight into the new table loses the cover links: the new table's
-- self-referencing foreign key points at the table that still exists
-- under the old name, so the implicit "DELETE FROM" that DROP TABLE
-- performs with foreign keys enabled fires that "ON DELETE SET NULL"
-- against the rows that were already copied - every cover loses the
-- assignment it covers. The staging table carries no foreign key, so
-- nothing fires while the old table is dropped.
--
-- The PRAGMA below is a no-op inside the transaction golang-migrate
-- runs each migration in (SQLite ignores it mid-transaction), and the
-- rebuild no longer depends on it.

PRAGMA foreign_keys = OFF;

-- Recreate leave_records table with CASCADE
CREATE TABLE leave_records_new (
    id TEXT PRIMARY KEY,
    member_id TEXT NOT NULL,
    start_date DATE NOT NULL,
    end_date DATE NOT NULL,
    cover_member_id TEXT,
    status TEXT NOT NULL,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (member_id) REFERENCES team_members(id) ON DELETE CASCADE,
    FOREIGN KEY (cover_member_id) REFERENCES team_members(id) ON DELETE SET NULL
);

-- Copy data
INSERT INTO leave_records_new SELECT * FROM leave_records;

-- Drop old table
DROP TABLE leave_records;

-- Rename new table
ALTER TABLE leave_records_new RENAME TO leave_records;

-- Recreate index
CREATE INDEX IF NOT EXISTS idx_leave_records_date ON leave_records(start_date, end_date);

-- Stage the rota_assignments rows before the old table goes away
CREATE TABLE rota_assignments_stage AS
    SELECT id, date, member_id, is_cover, original_assignment_id, created_at
    FROM rota_assignments;

-- Drop old table
DROP TABLE rota_assignments;

-- Recreate rota_assignments table with CASCADE
CREATE TABLE rota_assignments (
    id TEXT PRIMARY KEY,
    date DATE NOT NULL,
    member_id TEXT NOT NULL,
    is_cover INTEGER DEFAULT 0,
    original_assignment_id TEXT,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (member_id) REFERENCES team_members(id) ON DELETE CASCADE,
    FOREIGN KEY (original_assignment_id) REFERENCES rota_assignments(id) ON DELETE SET NULL,
    UNIQUE(date, is_cover)
);

-- Copy data back
INSERT INTO rota_assignments (id, date, member_id, is_cover, original_assignment_id, created_at)
    SELECT id, date, member_id, is_cover, original_assignment_id, created_at
    FROM rota_assignments_stage;

-- Drop the staging table
DROP TABLE rota_assignments_stage;

-- Recreate indexes
CREATE INDEX IF NOT EXISTS idx_rota_assignments_date ON rota_assignments(date);
CREATE INDEX IF NOT EXISTS idx_rota_assignments_member ON rota_assignments(member_id);

-- Recreate calendar_subscriptions table with CASCADE
CREATE TABLE calendar_subscriptions_new (
    id TEXT PRIMARY KEY,
    member_id TEXT NOT NULL,
    token TEXT UNIQUE NOT NULL,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (member_id) REFERENCES team_members(id) ON DELETE CASCADE
);

-- Copy data
INSERT INTO calendar_subscriptions_new SELECT * FROM calendar_subscriptions;

-- Drop old table
DROP TABLE calendar_subscriptions;

-- Rename new table
ALTER TABLE calendar_subscriptions_new RENAME TO calendar_subscriptions;

-- Recreate index
CREATE INDEX IF NOT EXISTS idx_calendar_subscriptions_token ON calendar_subscriptions(token);

PRAGMA foreign_keys = ON;
