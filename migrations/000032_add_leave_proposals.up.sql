-- Leave proposals: the intent stage between "an employee wants these days
-- off" and "the leave is real and the rota engine has found a cover".
-- leave_records stays the record of reality; this table holds what has been
-- asked for but not yet decided.
CREATE TABLE IF NOT EXISTS leave_proposals (
    id            TEXT PRIMARY KEY,
    member_id     TEXT NOT NULL,
    start_date    DATE NOT NULL,
    end_date      DATE NOT NULL,
    leave_type    TEXT NOT NULL DEFAULT 'leave' CHECK (leave_type IN ('leave', 'conference')),
    status        TEXT NOT NULL DEFAULT 'proposed'
                  CHECK (status IN ('proposed', 'approved', 'denied', 'cancelled')),
    note          TEXT,
    decided_by    TEXT REFERENCES users(id) ON DELETE SET NULL,
    decided_at    DATETIME,
    denial_reason TEXT,
    created_at    DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (member_id) REFERENCES team_members(id) ON DELETE CASCADE,
    CHECK (end_date >= start_date)
);

CREATE INDEX IF NOT EXISTS idx_leave_proposals_status_date
    ON leave_proposals(status, start_date);
CREATE INDEX IF NOT EXISTS idx_leave_proposals_member
    ON leave_proposals(member_id, start_date);

-- Traceability: the leave row remembers which proposal created it.
ALTER TABLE leave_records ADD COLUMN source_proposal_id TEXT
    REFERENCES leave_proposals(id) ON DELETE SET NULL;
