package database

import (
	"context"
	"time"

	"github.com/inful/madhatter/internal/database/sqlc"
)

// coPresenceCohortPad is the index of the third cohort slot
// in the GetLatestCoPresencePerMember IN list. Matches the
// coPresenceCohortCap constant in the wfh service.
const coPresenceCohortPad = 2

// RecordWFHCoPresencePair inserts a single co-presence pair for
// (working_date, member_id_a, member_id_b). Idempotent: the
// UNIQUE(working_date, a, b) constraint plus INSERT OR IGNORE
// mean repeated calls are no-ops. Self-pairs (a == b) are a
// silent no-op. The canonical ordering (member_id_a <
// member_id_b) is enforced in InsertWFHCoPresencePair before
// insert so the table's CHECK constraint is never tripped —
// callers don't have to pre-sort.
//
// This is the error-only convenience: tests use it for fixture
// insertion. For the (inserted, error) bool return used by the
// picker and backfill, see InsertWFHCoPresencePair.
//
// Used by the co-presence writer (step 10 of
// plans/assigned-wfh-plan.md) which calls this in O(n²)
// pairs for the on-site set of a past date, and by the
// eventual-consistent backfill (step 11) which calls it
// across the last N working days.
//
// The co_presence_id is generated here (not by the caller) so
// the writer path stays simple — callers don't need to
// import a UUID library just to record co-presence.
func (db *DB) RecordWFHCoPresencePair(ctx context.Context, workingDate, memberIDA, memberIDB string) error {
	_, err := db.InsertWFHCoPresencePair(ctx, workingDate, memberIDA, memberIDB)
	return err
}

// InsertWFHCoPresencePair is the same as RecordWFHCoPresencePair
// but returns whether a row was actually inserted (true) or
// skipped as a duplicate (false). The picker and backfill
// paths use this to count actual writes without re-reading
// the table.
func (db *DB) InsertWFHCoPresencePair(ctx context.Context, workingDate, memberIDA, memberIDB string) (bool, error) {
	if memberIDA == "" || memberIDB == "" || workingDate == "" {
		return false, ErrWFHInvalidDate
	}
	if memberIDA == memberIDB {
		return false, nil
	}
	if memberIDA > memberIDB {
		memberIDA, memberIDB = memberIDB, memberIDA
	}
	id := "co-pres-" + workingDate + "-" + memberIDA + "-" + memberIDB
	result, err := db.queries.RecordWFHCoPresencePair(ctx, sqlc.RecordWFHCoPresencePairParams{
		CoPresenceID: id,
		WorkingDate:  parseCoPresenceDate(workingDate),
		MemberIDA:    memberIDA,
		MemberIDB:    memberIDB,
	})
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return rows > 0, nil
}

// HasCoPresenceForDate reports whether a day already has co-presence
// rows.
//
// The backfill writes a day's pairs once. Writing them again is a
// no-op per row, but each no-op is still its own write transaction on
// the single SQLite writer — the backfill runs every settlement tick.
func (db *DB) HasCoPresenceForDate(ctx context.Context, workingDate string) (bool, error) {
	found, err := db.queries.HasCoPresenceForDate(ctx, parseCoPresenceDate(workingDate))
	if err != nil {
		return false, err
	}
	return found > 0, nil
}

// parseCoPresenceDate parses YYYY-MM-DD for the co-presence
// writer. Errors fall back to today so a malformed date in the
// writer path doesn't crash the scheduler — the co-presence
// row will land on today instead of the intended date, which
// the daily backfill will then correct.
func parseCoPresenceDate(dateStr string) time.Time {
	t, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		return time.Now().UTC()
	}
	return t
}

// PruneWFHCoPresenceOlderThan hard-deletes co-presence rows
// whose working_date is strictly before the cutoff. The
// cutoff is computed in code as (today -
// WFH_COPRESENCE_RETENTION_DAYS); the env loader validates
// the retention >= horizon invariant at boot. Called by the
// scheduler (step 11 of plans/assigned-wfh-plan.md) after
// each settlement tick.
//
// The cutoff is wrapped in julianday() at the SQL layer
// (julianday(working_date) < julianday(?)) so the comparison
// is numeric regardless of the stored working_date format
// (RFC3339 20-byte via time.Time, 10-byte YYYY-MM-DD via
// raw SQL, etc). See v0.31.6 — the rewrite is preemptive
// defensive coding because the function was previously
// dead code, but the comment said "called by the scheduler"
// so we don't want it to misbehave when a caller wires up.
func (db *DB) PruneWFHCoPresenceOlderThan(ctx context.Context, cutoff time.Time) error {
	_, err := db.queries.PruneCoPresenceOlderThan(ctx, cutoff)
	return err
}

// GetLatestCoPresencePerMember returns, for every member, the most
// recent working_date on which they were on-site with any member of
// cohortIDs, within the horizon window [start, end).
//
// The map is keyed by member id; a member with no co-presence
// history with the cohort in the window is absent from it.
//
// This is the batched form of GetLatestCoPresenceWithCohort: the
// picker scores every candidate against the same cohort, and asking
// per candidate was two queries per candidate, per date, on every
// settlement tick. The two queries here answer the question for the
// whole team at once, and the caller looks the candidate up.
//
// The cohort is padded to three slots with empty sentinels, the same
// way the per-candidate queries pad it, so the SQL's placeholder
// count does not change with the cohort's size.
func (db *DB) GetLatestCoPresencePerMember(ctx context.Context, cohortIDs []string, start, end time.Time) (map[string]time.Time, error) {
	a, b, c := padCohort(cohortIDs)

	rowsB, err := db.queries.GetLatestCoPresenceWithCohortBPerMember(ctx, sqlc.GetLatestCoPresenceWithCohortBPerMemberParams{
		Julianday:   start,
		Julianday_2: end,
		MemberIDB:   a,
		MemberIDB_2: b,
		MemberIDB_3: c,
	})
	if err != nil {
		return nil, err
	}
	rowsA, err := db.queries.GetLatestCoPresenceWithCohortAPerMember(ctx, sqlc.GetLatestCoPresenceWithCohortAPerMemberParams{
		Julianday:   start,
		Julianday_2: end,
		MemberIDA:   a,
		MemberIDA_2: b,
		MemberIDA_3: c,
	})
	if err != nil {
		return nil, err
	}

	out := make(map[string]time.Time, len(rowsA)+len(rowsB))
	keep := func(memberID string, julian float64) {
		day, ok := julianDayToTime(julian)
		if !ok {
			return
		}
		if current, known := out[memberID]; !known || day.After(current) {
			out[memberID] = day
		}
	}
	for _, row := range rowsB {
		keep(row.MemberID, row.LastDay)
	}
	for _, row := range rowsA {
		keep(row.MemberID, row.LastDay)
	}
	return out, nil
}

// padCohort returns the cohort padded to three slots with empty
// sentinels, the same way the per-candidate queries pad it, so the
// SQL's placeholder count does not change with the cohort's size.
func padCohort(cohortIDs []string) (string, string, string) {
	a, b, c := "", "", ""
	if len(cohortIDs) > 0 {
		a = cohortIDs[0]
	}
	if len(cohortIDs) > 1 {
		b = cohortIDs[1]
	}
	if len(cohortIDs) > coPresenceCohortPad {
		c = cohortIDs[coPresenceCohortPad]
	}
	return a, b, c
}

// secondsPerDay is how many seconds a day has, for the Julian day
// conversion.
const secondsPerDay = 86400

// julianDayToTime converts a Julian day number back into a time.
// SQLite's julianday() counts from noon, so the conversion adds the
// half-day offset back.
func julianDayToTime(julian float64) (time.Time, bool) {
	if julian == 0 {
		return time.Time{}, false
	}
	// Julian day 2440587.5 is 1970-01-01T00:00:00Z.
	const julianUnixEpoch = 2440587.5
	return time.Unix(int64((julian-julianUnixEpoch)*secondsPerDay), 0).UTC(), true
}
