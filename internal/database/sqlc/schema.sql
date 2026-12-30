-- Support Rota Database Schema
-- This schema is used by sqlc to generate type-safe Go code

-- Enable foreign keys (sqlc will handle this, but documented for reference)
-- PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS team_members (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    email TEXT UNIQUE NOT NULL,
    is_active INTEGER DEFAULT 1,
    is_exempt_from_assignment INTEGER NOT NULL DEFAULT 0,
    recurring_wfh_monday INTEGER NOT NULL DEFAULT 0,
    recurring_wfh_tuesday INTEGER NOT NULL DEFAULT 0,
    recurring_wfh_wednesday INTEGER NOT NULL DEFAULT 0,
    recurring_wfh_thursday INTEGER NOT NULL DEFAULT 0,
    recurring_wfh_friday INTEGER NOT NULL DEFAULT 0,
    birthdate DATE,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS leave_records (
    id               TEXT PRIMARY KEY,
    member_id        TEXT NOT NULL,
    start_date       DATE NOT NULL,
    end_date         DATE NOT NULL,
    cover_member_id  TEXT,
    status           TEXT NOT NULL,
    leave_type       TEXT NOT NULL DEFAULT 'leave' CHECK (leave_type IN ('leave', 'conference')),
    source_proposal_id TEXT REFERENCES leave_proposals(id) ON DELETE SET NULL,
    filed_by         TEXT,
    created_at       DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (member_id) REFERENCES team_members(id) ON DELETE CASCADE,
    FOREIGN KEY (cover_member_id) REFERENCES team_members(id) ON DELETE SET NULL
);

-- The intent stage: a proposed leave request that has not been decided yet.
CREATE TABLE IF NOT EXISTS leave_proposals (
    id TEXT PRIMARY KEY,
    member_id TEXT NOT NULL,
    start_date DATE NOT NULL,
    end_date DATE NOT NULL,
    leave_type TEXT NOT NULL DEFAULT 'leave' CHECK (leave_type IN ('leave', 'conference')),
    status TEXT NOT NULL DEFAULT 'proposed' CHECK (status IN ('proposed', 'approved', 'denied', 'cancelled')),
    -- created_by has no foreign key: migration 000039 added the
    -- column to an existing table, and SQLite cannot add one to an
    -- existing column without rebuilding the table. The reference is
    -- enforced by the application (the writer is the session's own
    -- user). decided_by was in the table from the start and does have
    -- one.
    created_by TEXT,
    decided_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    decided_at DATETIME,
    denial_reason TEXT,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (member_id) REFERENCES team_members(id) ON DELETE CASCADE,
    CHECK (end_date >= start_date)
);

CREATE INDEX IF NOT EXISTS idx_leave_proposals_status_date
    ON leave_proposals(status, start_date);
CREATE INDEX IF NOT EXISTS idx_leave_proposals_member
    ON leave_proposals(member_id, start_date);
-- The requests page lists the proposals from a date on, ordered by
-- start_date; the two indexes above lead with a status or a member,
-- so the query had to scan the table and sort. See migration 000037.
CREATE INDEX IF NOT EXISTS idx_leave_proposals_start_date
    ON leave_proposals(start_date, created_at);

CREATE TABLE IF NOT EXISTS rota_assignments (
    id TEXT PRIMARY KEY,
    date DATE NOT NULL,
    member_id TEXT NOT NULL,
    is_cover INTEGER DEFAULT 0,
    original_assignment_id TEXT,
    is_swapped INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (member_id) REFERENCES team_members(id) ON DELETE CASCADE,
    FOREIGN KEY (original_assignment_id) REFERENCES rota_assignments(id) ON DELETE SET NULL,
    UNIQUE(date, is_cover)
);

CREATE TABLE IF NOT EXISTS calendar_subscriptions (
    id TEXT PRIMARY KEY,
    member_id TEXT NOT NULL,
    token TEXT UNIQUE NOT NULL,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    last_used_at DATETIME,
    last_used_rota_at DATETIME,
    last_used_meetings_at DATETIME,
    FOREIGN KEY (member_id) REFERENCES team_members(id) ON DELETE CASCADE
);

-- OAuth2 Authentication Tables
CREATE TABLE IF NOT EXISTS users (
    id TEXT PRIMARY KEY,
    email TEXT UNIQUE NOT NULL,
    name TEXT NOT NULL,
    provider TEXT NOT NULL,
    provider_id TEXT NOT NULL,
    is_admin INTEGER DEFAULT 0,
    is_active INTEGER DEFAULT 1,
    deactivated_at DATETIME,
    -- The address the account had before it was moved onto the member's
    -- address (the adoption). The first one is kept.
    original_email TEXT,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(provider, provider_id)
);

CREATE TABLE IF NOT EXISTS sessions (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL,
    token TEXT UNIQUE NOT NULL,
    expires_at DATETIME NOT NULL,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);

-- Indexes for better query performance
CREATE INDEX IF NOT EXISTS idx_leave_records_date ON leave_records(start_date, end_date);
CREATE INDEX IF NOT EXISTS idx_leave_records_member ON leave_records(member_id);
CREATE INDEX IF NOT EXISTS idx_rota_assignments_date ON rota_assignments(date);
CREATE INDEX IF NOT EXISTS idx_rota_assignments_member ON rota_assignments(member_id);
CREATE INDEX IF NOT EXISTS idx_calendar_subscriptions_token ON calendar_subscriptions(token);
-- The member's own subscriptions are read by member_id; the table
-- had no index on it, so the read scanned every row.
CREATE INDEX IF NOT EXISTS idx_calendar_subscriptions_member ON calendar_subscriptions(member_id);
-- The stale-subscription cleanup ORs last_used_at with created_at, so
-- neither column's index alone serves it. See migration 000037.
CREATE INDEX IF NOT EXISTS idx_calendar_subscriptions_last_used
    ON calendar_subscriptions(last_used_at, created_at);
CREATE INDEX IF NOT EXISTS idx_users_email ON users(email);
CREATE INDEX IF NOT EXISTS idx_users_provider ON users(provider, provider_id);
CREATE INDEX IF NOT EXISTS idx_sessions_token ON sessions(token);
CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires_at);
-- The expired-session cleanup compares expires_at through datetime(),
-- which stops the plain index above from serving it, and the cleanup
-- runs every 15 minutes. An expression index on the same expression
-- can: SQLite matches the query's expression against the indexed one.
-- See migration 000037.
CREATE INDEX IF NOT EXISTS idx_sessions_expires_julian
    ON sessions(datetime(expires_at));

-- API Token Authentication Tables
CREATE TABLE IF NOT EXISTS api_tokens (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL,
    name TEXT NOT NULL,
    token_hash TEXT UNIQUE NOT NULL,
    is_active INTEGER DEFAULT 1,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    expires_at DATETIME,
    last_used_at DATETIME,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_api_tokens_user ON api_tokens(user_id);
CREATE INDEX IF NOT EXISTS idx_api_tokens_token_hash ON api_tokens(token_hash);
CREATE INDEX IF NOT EXISTS idx_api_tokens_active ON api_tokens(is_active);

-- HAT Day Swap Requests
CREATE TABLE IF NOT EXISTS hat_swaps (
    id                      TEXT PRIMARY KEY,
    requester_assignment_id TEXT NOT NULL,
    target_assignment_id    TEXT NOT NULL,
    requester_member_id     TEXT NOT NULL,
    target_member_id        TEXT NOT NULL,
    status                  TEXT NOT NULL DEFAULT 'pending'
                            CHECK (status IN ('pending', 'accepted', 'rejected', 'cancelled')),
    created_at              DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at              DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (requester_assignment_id) REFERENCES rota_assignments(id) ON DELETE CASCADE,
    FOREIGN KEY (target_assignment_id)    REFERENCES rota_assignments(id) ON DELETE CASCADE,
    FOREIGN KEY (requester_member_id)     REFERENCES team_members(id) ON DELETE CASCADE,
    FOREIGN KEY (target_member_id)        REFERENCES team_members(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_hat_swaps_requester ON hat_swaps(requester_member_id, status);
CREATE INDEX IF NOT EXISTS idx_hat_swaps_target    ON hat_swaps(target_member_id, status);
CREATE INDEX IF NOT EXISTS idx_hat_swaps_requester_assignment ON hat_swaps(requester_assignment_id, status);
CREATE INDEX IF NOT EXISTS idx_hat_swaps_target_assignment    ON hat_swaps(target_assignment_id, status);

CREATE TRIGGER IF NOT EXISTS trg_hat_swaps_pending_insert
BEFORE INSERT ON hat_swaps
WHEN NEW.status = 'pending'
BEGIN
    SELECT RAISE(FAIL, 'pending swap already exists for one of the assignments')
    WHERE EXISTS (
        SELECT 1
        FROM hat_swaps
        WHERE status = 'pending'
          AND (
              requester_assignment_id IN (NEW.requester_assignment_id, NEW.target_assignment_id)
              OR target_assignment_id IN (NEW.requester_assignment_id, NEW.target_assignment_id)
          )
    );
END;

CREATE TRIGGER IF NOT EXISTS trg_hat_swaps_pending_update
BEFORE UPDATE OF requester_assignment_id, target_assignment_id, status ON hat_swaps
WHEN NEW.status = 'pending'
BEGIN
    SELECT RAISE(FAIL, 'pending swap already exists for one of the assignments')
    WHERE EXISTS (
        SELECT 1
        FROM hat_swaps
        WHERE id <> NEW.id
          AND status = 'pending'
          AND (
              requester_assignment_id IN (NEW.requester_assignment_id, NEW.target_assignment_id)
              OR target_assignment_id IN (NEW.requester_assignment_id, NEW.target_assignment_id)
          )
    );
END;

-- A swap moves the duty to somebody else: the two members must
-- differ. The application rejects a self-swap at the API boundary;
-- these triggers reject it at the storage layer, whatever path the
-- row came in through. See migration 000028.
CREATE TRIGGER IF NOT EXISTS trg_hat_swaps_no_self_swap_insert
BEFORE INSERT ON hat_swaps
WHEN NEW.requester_member_id = NEW.target_member_id
BEGIN
    SELECT RAISE(ABORT, 'hat_swaps: requester_member_id and target_member_id must differ');
END;

CREATE TRIGGER IF NOT EXISTS trg_hat_swaps_no_self_swap_update
BEFORE UPDATE OF requester_member_id, target_member_id ON hat_swaps
WHEN NEW.requester_member_id = NEW.target_member_id
BEGIN
    SELECT RAISE(ABORT, 'hat_swaps: requester_member_id and target_member_id must differ');
END;

-- Work-From-Home Requests
CREATE TABLE IF NOT EXISTS wfh_requests (
    id              TEXT PRIMARY KEY,
    member_id       TEXT NOT NULL,
    date            DATE NOT NULL,
    status          TEXT NOT NULL DEFAULT 'pending'
                    CHECK (status IN ('pending', 'approved', 'denied', 'cancelled', 'withdrawn')),
    is_recurring    INTEGER NOT NULL DEFAULT 0,
    is_admin_marked INTEGER NOT NULL DEFAULT 0,
    origin          TEXT NOT NULL DEFAULT 'ad_hoc'
                    CHECK (origin IN ('ad_hoc', 'recurring', 'assigned', 'swap')),
    created_at      DATETIME DEFAULT CURRENT_TIMESTAMP,
    settled_at      DATETIME,
    withdrawn_by    TEXT,
    withdrawn_at    DATETIME,
    marked_by       TEXT,
    marked_at       DATETIME,
    denial_reason   TEXT,
    FOREIGN KEY (member_id)    REFERENCES team_members(id) ON DELETE CASCADE,
    FOREIGN KEY (withdrawn_by) REFERENCES users(id)        ON DELETE SET NULL,
    FOREIGN KEY (marked_by)    REFERENCES users(id)        ON DELETE SET NULL,
    UNIQUE(member_id, date)
);

CREATE INDEX IF NOT EXISTS idx_wfh_requests_date           ON wfh_requests(date);
CREATE INDEX IF NOT EXISTS idx_wfh_requests_member         ON wfh_requests(member_id);
CREATE INDEX IF NOT EXISTS idx_wfh_requests_status         ON wfh_requests(status);
CREATE INDEX IF NOT EXISTS idx_wfh_requests_recurring      ON wfh_requests(member_id, date, is_recurring);
CREATE INDEX IF NOT EXISTS idx_wfh_requests_admin_marked   ON wfh_requests(member_id, date, is_admin_marked);
CREATE INDEX IF NOT EXISTS idx_wfh_requests_origin_date    ON wfh_requests(origin, date);
-- The WFH queries compare dates through julianday(date): the driver
-- writes a time.Time as RFC3339 while the column holds a plain date,
-- so the comparison has to be numeric. See migration 000031.
CREATE INDEX IF NOT EXISTS idx_wfh_requests_julian_date
    ON wfh_requests(julianday(date));

-- Notification Outbox
CREATE TABLE IF NOT EXISTS notification_outbox (
    id              TEXT PRIMARY KEY,
    event_kind      TEXT NOT NULL,
    channel         TEXT NOT NULL,
    recipient       TEXT NOT NULL,
    recipient_name  TEXT,
    subject         TEXT NOT NULL,
    body            TEXT NOT NULL,
    unsubscribe_url TEXT,
    attempts        INTEGER NOT NULL DEFAULT 0,
    last_error      TEXT,
    next_attempt_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    status          TEXT NOT NULL DEFAULT 'pending'
                    CHECK (status IN ('pending', 'sent', 'dead')),
    created_at      DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    sent_at         DATETIME
);

CREATE INDEX IF NOT EXISTS idx_outbox_pending_due
    ON notification_outbox(status, next_attempt_at)
    WHERE status = 'pending';
-- The daily purge compares the created_at column through
-- julianday(), which stops the plain index above from serving it.
-- An expression index on the same expression can: SQLite matches the
-- query's expression against the indexed one. See migration 000037.
CREATE INDEX IF NOT EXISTS idx_outbox_created_julian
    ON notification_outbox(julianday(created_at));

-- Notification Preferences (per-member unsubscribe)
CREATE TABLE IF NOT EXISTS notification_preferences (
    member_id       TEXT PRIMARY KEY,
    email_enabled   INTEGER NOT NULL DEFAULT 1,
    disabled_at     DATETIME,
    updated_at      DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (member_id) REFERENCES team_members(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_notification_preferences_disabled
    ON notification_preferences(email_enabled)
    WHERE email_enabled = 0;

-- Cover rotation state. Stores the last computed cover index and the
-- date it was computed for. The cover for any date D is
-- (state.last_index + working_days(state.last_date, D)) % team_size,
-- where working_days excludes weekends and holidays. The engine only
-- ever queries for dates >= state.last_date. See migration 000017 and
-- Engine.coverRotationIndex in internal/rota.
--
-- last_reassign_date / last_reassign_index are the R2 anchor used by
-- The R2 (cover) rotation state. Stores the last cover day written,
-- the slot it used, and the member who covered. The rotation follows
-- the member rather than by their slot in the alphabetical list, so a
-- roster change does not shift the rotation -- the same shape as
-- r1_rotation_state. The stored slot is the fallback for an anchor
-- member who has left the team.
--
-- The ReassignCovers-only checkpoint columns (last_reassign_date,
-- last_reassign_index) were dropped in migration 000042: the
-- algorithm keeps its own in-memory cursor, and the row was written
-- for every cover day and read by nothing.
CREATE TABLE IF NOT EXISTS cover_rotation_state (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    last_date DATE NOT NULL,
    last_index INTEGER NOT NULL,
    -- The member who covered on last_date.
    last_member_id TEXT
);

-- R1 (original-HAT) rotation state. Stores the last written
-- original-assignment index and the date it was written for. The
-- R1 index for a given date D is
-- (state.last_index + working_days(state.last_date, D)) % team_size.
-- The R1 state advances only when a new original assignment is
-- written (see Engine.advanceR1RotationState), which is a
-- different write rule from R2's — R2 advances on every
-- cover-index computation. The two rotations are kept in
-- separate tables to avoid an INSERT in one path corrupting the
-- other's state. See migration 000018 and Engine.r1RotationIndex
-- in internal/rota.
--
-- Migration 000030 gave the table the same single-row shape as
-- cover_rotation_state: before that it had no key at all, so the
-- "INSERT OR REPLACE" write appended rows instead of replacing
-- one, and the keyless read returned an arbitrary (the oldest)
-- row — which froze the R1 anchor at the first state ever
-- written. See migrations/000030_fix_r1_rotation_state.up.sql.
CREATE TABLE IF NOT EXISTS r1_rotation_state (
    id              INTEGER PRIMARY KEY CHECK (id = 1),
    last_date       DATE NOT NULL,
    last_index      INTEGER NOT NULL,
    -- The member who was on duty on last_date. The rotation is keyed
    -- by the person rather than by their slot in the alphabetical
    -- list, so a roster change does not shift the rotation.
    last_member_id  TEXT
);
-- Co-presence history for the seat-cap picker tiebreaker. Records
-- unordered pairs (member_id_a < member_id_b) of members who were
-- on-site together on a working day. The picker (step 9 of
-- plans/assigned-wfh-plan.md) reads this for the
-- "haven't been on-site with the cohort recently" tiebreaker.
-- Three access patterns (date scan, member-a scan, member-b
-- scan) are covered by the three indexes below. See migration
-- 000027.
CREATE TABLE IF NOT EXISTS wfh_co_presence (
    co_presence_id TEXT PRIMARY KEY,
    working_date DATE NOT NULL,
    member_id_a TEXT NOT NULL,
    member_id_b TEXT NOT NULL,
    recorded_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (member_id_a) REFERENCES team_members(id) ON DELETE CASCADE,
    FOREIGN KEY (member_id_b) REFERENCES team_members(id) ON DELETE CASCADE,
    UNIQUE(working_date, member_id_a, member_id_b),
    CHECK (member_id_a < member_id_b)
);

CREATE INDEX IF NOT EXISTS idx_wfh_co_presence_date     ON wfh_co_presence(working_date);
-- The prune compares working_date through julianday(), which stops
-- the plain index above from serving it, and the prune runs on every
-- settlement tick over a table that holds C(n,2) pairs per working
-- day. An expression index on the same expression can: SQLite matches
-- the query's expression against the indexed one. See migration 000037.
CREATE INDEX IF NOT EXISTS idx_wfh_co_presence_julian_date
    ON wfh_co_presence(julianday(working_date));
CREATE INDEX IF NOT EXISTS idx_wfh_co_presence_member_a ON wfh_co_presence(member_id_a, working_date);
CREATE INDEX IF NOT EXISTS idx_wfh_co_presence_member_b ON wfh_co_presence(member_id_b, working_date);

-- Swap mechanic for the seat-cap picker (Phase 3 of
-- plans/assigned-wfh-plan.md). When the picker assigns WFH
-- to a member, that member can request a swap to a willing
-- on-site teammate. The cap stays met across the swap: the
-- original assigned WFH is withdrawn and a new WFH row is
-- inserted for the target with origin='swap'. Single-
-- transaction update. See migration 000025.
CREATE TABLE IF NOT EXISTS wfh_assignment_swaps (
    id TEXT PRIMARY KEY,
    requester_wfh_request_id TEXT NOT NULL,
    target_member_id TEXT NOT NULL,
    swap_date DATE NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'accepted', 'rejected', 'cancelled')),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    resolved_at DATETIME,
    FOREIGN KEY (requester_wfh_request_id) REFERENCES wfh_requests(id) ON DELETE CASCADE,
    FOREIGN KEY (target_member_id) REFERENCES team_members(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_wfh_assignment_swaps_target    ON wfh_assignment_swaps(target_member_id, status);
CREATE INDEX IF NOT EXISTS idx_wfh_assignment_swaps_date      ON wfh_assignment_swaps(swap_date);
CREATE INDEX IF NOT EXISTS idx_wfh_assignment_swaps_requester ON wfh_assignment_swaps(requester_wfh_request_id);
-- One pending swap per assigned WFH row. The rule was enforced only
-- in the handler, so two concurrent submissions both inserted. A
-- partial unique index expresses it directly: only the pending rows
-- are constrained, so a new swap can be opened after the previous one
-- was accepted, rejected or cancelled. See migration 000038.
CREATE UNIQUE INDEX IF NOT EXISTS idx_wfh_assignment_swaps_one_pending
    ON wfh_assignment_swaps(requester_wfh_request_id)
    WHERE status = 'pending';

-- Significant dates: the workplace dates people must not miss — the
-- deadline for proposing leave for a given period, the day the office
-- closes for maintenance, the day a conference starts. An admin
-- manages them at runtime; the app shows them where people act on
-- them. date is the occurrence date for a one-shot item and the first
-- occurrence for a yearly one; recurrence is 'none' or 'yearly';
-- lead_days is NULL when the item uses the global default
-- (SIGNIFICANT_DATES_AHEAD_DAYS). See migration 000036.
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
