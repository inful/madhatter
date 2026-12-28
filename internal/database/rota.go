package database

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/dates"
)

func (db *DB) CreateRotaAssignment(ctx context.Context, date, memberID string, isCover bool, originalAssignmentID *string) (string, error) {
	if date == "" || memberID == "" {
		return "", errors.New("date and member_id are required")
	}

	// Verify member exists. A member that is not on file is the
	// caller's mistake; a broken database is not, and the two must
	// not look the same.
	if _, err := db.queries.GetMemberByID(ctx, memberID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrMemberNotFound
		}
		return "", err
	}

	id := uuid.New().String()
	dateTime, err := time.Parse("2006-01-02", date)
	if err != nil {
		return "", err
	}

	params := sqlc.CreateRotaAssignmentParams{
		ID:       id,
		Date:     dateTime,
		MemberID: memberID,
		IsCover:  sql.NullInt64{Int64: boolToInt(isCover), Valid: true},
	}

	if originalAssignmentID != nil {
		params.OriginalAssignmentID = sql.NullString{String: *originalAssignmentID, Valid: true}
	}

	_, err = db.queries.CreateRotaAssignment(ctx, params)
	return id, err
}

func (db *DB) GetAssignmentsByDate(ctx context.Context, date string) ([]RotaAssignment, error) {
	dateTime, err := time.Parse("2006-01-02", date)
	if err != nil {
		return nil, err
	}

	assignments, err := db.queries.GetAssignmentsByDate(ctx, dateTime)
	if err != nil {
		return nil, err
	}

	result := make([]RotaAssignment, len(assignments))
	for i := range assignments {
		a := &assignments[i]
		result[i] = RotaAssignment{
			ID:                   a.ID,
			Date:                 a.Date.Format("2006-01-02"),
			MemberID:             a.MemberID,
			IsCover:              a.IsCover.Valid && a.IsCover.Int64 == 1,
			IsSwapped:            a.IsSwapped == 1,
			OriginalAssignmentID: getNullString(a.OriginalAssignmentID),
			CreatedAt:            time.Time{},
			MemberName:           a.MemberName,
			MemberEmail:          a.MemberEmail,
		}
	}
	return result, nil
}

// HasAnyAssignmentBefore reports whether the rota has any assignment
// on or before the given date.
//
// The onboarding card only asks whether the rota has any history at
// all, so one row is enough: loading every row of the retention
// window to answer that was a full scan on every dashboard load.
func (db *DB) HasAnyAssignmentBefore(ctx context.Context, cutoff string) (bool, error) {
	cutoffTime, err := time.Parse("2006-01-02", cutoff)
	if err != nil {
		return false, err
	}
	found, err := db.queries.HasAnyAssignmentBefore(ctx, cutoffTime)
	if err != nil {
		return false, err
	}
	return found == 1, nil
}

// GetAssignmentsByDateRange returns all assignments between start and end dates (inclusive).
func (db *DB) GetAssignmentsByDateRange(ctx context.Context, startDate, endDate string) ([]RotaAssignment, error) {
	startDateTime, err := time.Parse("2006-01-02", startDate)
	if err != nil {
		return nil, err
	}

	endDateTime, err := time.Parse("2006-01-02", endDate)
	if err != nil {
		return nil, err
	}

	params := sqlc.GetAssignmentsByDateRangeParams{
		Date:   startDateTime,
		Date_2: endDateTime,
	}

	assignments, err := db.queries.GetAssignmentsByDateRange(ctx, params)
	if err != nil {
		return nil, err
	}

	result := make([]RotaAssignment, len(assignments))
	for i := range assignments {
		a := &assignments[i]
		result[i] = RotaAssignment{
			ID:                   a.ID,
			Date:                 a.Date.Format("2006-01-02"),
			MemberID:             a.MemberID,
			IsCover:              a.IsCover.Valid && a.IsCover.Int64 == 1,
			IsSwapped:            a.IsSwapped == 1,
			OriginalAssignmentID: getNullString(a.OriginalAssignmentID),
			CreatedAt:            time.Time{},
			MemberName:           a.MemberName,
			MemberEmail:          a.MemberEmail,
		}
	}
	return result, nil
}

// GetMostRecentCoverMemberID was removed when the cover rotation
// switched to a date-derivable index (see Engine.coverRotationIndex
// in internal/rota). The DB-anchored rotation was the source of the
// "same person always covers" bug and is no longer consulted.

// GetCoverRotationState returns the last computed cover rotation state
// (last_date, last_index, last_member_id). Returns sql.ErrNoRows if no
// state has been written yet; the caller is responsible for
// initializing the state row on first use.
//
// The member is what the rotation follows: the member list is
// alphabetical, so a roster change shifts every slot, and a slot
// anchor hands the day after a colleague joins back to the person who
// was on duty the day before. The stored slot is the fallback for an
// anchor member who has left the team.
func (db *DB) GetCoverRotationState(ctx context.Context) (time.Time, int, string, error) {
	row, err := db.queries.GetCoverRotationState(ctx)
	if err != nil {
		return time.Time{}, 0, "", err
	}
	return row.LastDate, int(row.LastIndex), row.LastMemberID.String, nil
}

// AdvanceCoverRotationState is the cover rotation's counterpart of
// AdvanceR1RotationState. The table is constrained to a single row,
// so this is the only write path.
func (db *DB) AdvanceCoverRotationState(ctx context.Context, date time.Time, index int, memberID string) error {
	if err := db.queries.SeedCoverRotationState(ctx, sqlc.SeedCoverRotationStateParams{
		LastDate:     date,
		LastIndex:    int64(index),
		LastMemberID: sql.NullString{String: memberID, Valid: memberID != ""},
	}); err != nil {
		return err
	}
	_, err := db.queries.UpdateCoverRotationStateIfNotOlder(ctx, sqlc.UpdateCoverRotationStateIfNotOlderParams{
		LastDate:     date,
		LastIndex:    int64(index),
		LastMemberID: sql.NullString{String: memberID, Valid: memberID != ""},
		Julianday:    date,
	})
	return err
}

// GetR1RotationState returns the R1 (original-HAT) rotation state:
// the date of the last written original assignment, the slot it used,
// and the member who held it. Returns sql.ErrNoRows if no R1
// assignment has been written yet. The R1 state lives in its own
// table (r1_rotation_state) so its write rules don't collide with
// the cover rotation's. The table holds a single row (id = 1), so
// this is either that row or no rows at all.
func (db *DB) GetR1RotationState(ctx context.Context) (time.Time, int, string, error) {
	row, err := db.queries.GetR1RotationState(ctx)
	if err != nil {
		return time.Time{}, 0, "", err
	}
	return row.LastDate, int(row.LastIndex), row.LastMemberID.String, nil
}

// AdvanceR1RotationState moves the R1 rotation anchor forward.
//
// The anchor is the last day written, in date order, and it only
// moves forward: a day filled in afterwards (a gap in the middle of
// the schedule) is older than the anchor, and moving the anchor back
// to it would make every later day derive from the gap.
//
// The guard lives in the statement. A read followed by a write left
// a window in which two writers could both read the old anchor,
// both pass a do-not-move-backwards check, and the later write win:
// the anchor would end up on an earlier day than the one that was
// really written last.
//
// The seed is a separate statement because it only ever fills an
// empty table, and INSERT OR IGNORE never overwrites a row that is
// already there.
func (db *DB) AdvanceR1RotationState(ctx context.Context, date time.Time, index int, memberID string) error {
	if err := db.queries.SeedR1RotationState(ctx, sqlc.SeedR1RotationStateParams{
		LastDate:     date,
		LastIndex:    int64(index),
		LastMemberID: sql.NullString{String: memberID, Valid: memberID != ""},
	}); err != nil {
		return err
	}
	_, err := db.queries.UpdateR1RotationStateIfNotOlder(ctx, sqlc.UpdateR1RotationStateIfNotOlderParams{
		LastDate:     date,
		LastIndex:    int64(index),
		LastMemberID: sql.NullString{String: memberID, Valid: memberID != ""},
		Julianday:    date,
	})
	return err
}

// GetLatestAssignmentDate returns the latest date that has any assignments.
func (db *DB) GetLatestAssignmentDate(ctx context.Context) (string, error) {
	// date() turns the stored timestamp into the plain "YYYY-MM-DD"
	// the callers want: the driver writes a date as an RFC3339
	// string, so the raw column would have to be sliced by hand.
	var maxDate sql.NullString
	query := `SELECT date(MAX(date)) FROM rota_assignments`
	if err := db.db.QueryRowContext(ctx, query).Scan(&maxDate); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	if !maxDate.Valid {
		return "", nil
	}
	return maxDate.String, nil
}

// DeleteAssignmentsInRange deletes all assignments within the specified date range (inclusive).
func (db *DB) DeleteAssignmentsInRange(ctx context.Context, startDate, endDate string) error {
	startDateTime, err := time.Parse("2006-01-02", startDate)
	if err != nil {
		return err
	}

	endDateTime, err := time.Parse("2006-01-02", endDate)
	if err != nil {
		return err
	}

	params := sqlc.DeleteAssignmentsByDateRangeParams{
		Date:   startDateTime,
		Date_2: endDateTime,
	}

	return db.queries.DeleteAssignmentsByDateRange(ctx, params)
}

// PruneAssignmentsBefore deletes the assignments dated before the
// cutoff.
//
// The rota table grows by two rows per business day — the original
// and its cover — and nothing removed them, so a long-lived
// installation grew without bound. The cutoff is the same horizon the
// leave records use (LeaveRetentionDays): the rota is a rolling
// window, so the older rows are history the app no longer reads.
//
// The delete goes through DeleteAssignmentsInRange, which deletes
// covers and originals together: a cover and the original it covers
// share a date, so one range removes both, and the self-reference
// (ON DELETE SET NULL) never fires on a row that survives.
func (db *DB) PruneAssignmentsBefore(ctx context.Context, cutoff string) error {
	return db.DeleteAssignmentsInRange(ctx, "1970-01-01", cutoff)
}

// PruneOldAssignments removes the assignments older than the leave
// retention window.
//
// The rota table grows by two rows per business day — the original
// and its cover — and nothing removed them, so a long-lived
// installation grew without bound. The cutoff is the same horizon the
// leave records use: the rota is a rolling window, so the older rows
// are history the app no longer reads.
func (db *DB) PruneOldAssignments(ctx context.Context) error {
	cutoff := time.Now().UTC().Truncate(dates.HoursPerDay*time.Hour).AddDate(0, 0, -LeaveRetentionDays)
	return db.PruneAssignmentsBefore(ctx, cutoff.Format("2006-01-02"))
}

// GetAssignmentByID returns a single RotaAssignment by its ID.
func (db *DB) GetAssignmentByID(ctx context.Context, id string) (*RotaAssignment, error) {
	a, err := db.queries.GetAssignmentByID(ctx, id)
	if err != nil {
		return nil, err
	}

	return &RotaAssignment{
		ID:                   a.ID,
		Date:                 a.Date.Format("2006-01-02"),
		MemberID:             a.MemberID,
		IsCover:              a.IsCover.Valid && a.IsCover.Int64 == 1,
		IsSwapped:            a.IsSwapped == 1,
		OriginalAssignmentID: getNullString(a.OriginalAssignmentID),
	}, nil
}

// GetCoveredOriginalIDsInRange returns the set of original (is_cover=0)
// rota assignment IDs that have at least one cover row referencing
// them in the given date range. Used by the calendar generators to
// suppress covered originals from the rendered feed — the dashboard
// hides covered originals via its presence snapshot, but the
// calendar walks the assignment list directly. Issue #54.
//
// Bounded by date range to keep the result set small even for a
// large team: typical use is the next 7-30 days, which produces a
// handful of covered originals in normal operation.
func (db *DB) GetCoveredOriginalIDsInRange(ctx context.Context, startDate, endDate string) (map[string]struct{}, error) {
	startDateTime, err := time.Parse("2006-01-02", startDate)
	if err != nil {
		return nil, err
	}
	endDateTime, err := time.Parse("2006-01-02", endDate)
	if err != nil {
		return nil, err
	}

	rows, err := db.queries.GetCoveredOriginalIDsInRange(ctx, sqlc.GetCoveredOriginalIDsInRangeParams{
		Date:   startDateTime,
		Date_2: endDateTime,
	})
	if err != nil {
		return nil, err
	}

	out := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		if r.Valid {
			out[r.String] = struct{}{}
		}
	}
	return out, nil
}

// GetFutureAssignmentsForMember returns all upcoming (today onwards) assignments for one member.
func (db *DB) GetFutureAssignmentsForMember(ctx context.Context, memberID string) ([]RotaAssignment, error) {
	rows, err := db.queries.GetFutureAssignmentsForMember(ctx, memberID)
	if err != nil {
		return nil, err
	}

	result := make([]RotaAssignment, len(rows))
	for i := range rows {
		a := &rows[i]
		result[i] = RotaAssignment{
			ID:          a.ID,
			Date:        a.Date.Format("2006-01-02"),
			MemberID:    a.MemberID,
			IsCover:     a.IsCover.Valid && a.IsCover.Int64 == 1,
			IsSwapped:   a.IsSwapped == 1,
			MemberName:  a.MemberName,
			MemberEmail: a.MemberEmail,
		}
	}

	return result, nil
}

// GetFutureAssignments returns all upcoming (today onwards) assignments for all members.
func (db *DB) GetFutureAssignments(ctx context.Context) ([]RotaAssignment, error) {
	rows, err := db.queries.GetFutureAssignments(ctx)
	if err != nil {
		return nil, err
	}

	result := make([]RotaAssignment, len(rows))
	for i := range rows {
		a := &rows[i]
		result[i] = RotaAssignment{
			ID:          a.ID,
			Date:        a.Date.Format("2006-01-02"),
			MemberID:    a.MemberID,
			IsCover:     a.IsCover.Valid && a.IsCover.Int64 == 1,
			IsSwapped:   a.IsSwapped == 1,
			MemberName:  a.MemberName,
			MemberEmail: a.MemberEmail,
		}
	}

	return result, nil
}
