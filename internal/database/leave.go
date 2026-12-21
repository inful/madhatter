package database

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/database/sqlc"
)

// ErrLeaveNotFound is returned when the leave record a caller named
// does not exist.
//
// A missing row is not a server fault: the caller asked for a record
// that is not there, and the web surface answers 404 instead of 500.
var ErrLeaveNotFound = errors.New("leave record not found")

// firstNonEmpty returns the first non-empty string, or "" when there
// is none. The variadic filedBy argument carries an optional value.
func firstNonEmpty(values []string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// CreateLeaveRecord writes a leave record. filedBy is the user id of
// the session member who filed it, or "" when the record was written
// by the rota itself rather than by a person.
//
// The sick-leave path can file an absence for any member, so the
// record has to say who filed it: without it, neither the member nor
// the admin can tell that a colleague claimed the absence.
//
// The filedBy argument is variadic so the callers that file on the
// rota's behalf — the rota engine, the tests, the fixtures — keep
// their shape.
func (db *DB) CreateLeaveRecord(ctx context.Context, memberID, startDate, endDate, leaveType string, filedBy ...string) (string, error) {
	if memberID == "" || startDate == "" || endDate == "" {
		return "", errors.New("memberID, startDate, and endDate are required")
	}

	// Default missing/invalid type to plain leave so older callers (and
	// any in-flight form code) keep their previous behavior. The DB
	// CHECK constraint would catch invalid values anyway, but failing
	// at the boundary with a clearer message saves a round trip.
	if !IsValidLeaveType(leaveType) {
		leaveType = LeaveTypeLeave
	}

	// Verify member exists
	_, err := db.queries.GetMemberByID(ctx, memberID)
	if err != nil {
		return "", errors.New("member not found")
	}

	id := uuid.New().String()

	startTime, endTime, err := parseLeaveDates(startDate, endDate)
	if err != nil {
		return "", err
	}

	params := sqlc.CreateLeaveRecordParams{
		ID:               id,
		MemberID:         memberID,
		StartDate:        startTime,
		EndDate:          endTime,
		LeaveType:        leaveType,
		SourceProposalID: sql.NullString{},
		FiledBy:          nullableString(firstNonEmpty(filedBy)),
	}

	_, err = db.queries.CreateLeaveRecord(ctx, params)
	return id, err
}

func (db *DB) GetLeaveByDate(ctx context.Context, date string) ([]LeaveRecord, error) {
	// Parse date to time.Time for sqlc
	dateTime, err := time.Parse("2006-01-02", date)
	if err != nil {
		return nil, err
	}

	params := sqlc.GetLeaveByDateParams{
		StartDate: dateTime,
		EndDate:   dateTime,
	}

	leaveRecords, err := db.queries.GetLeaveByDate(ctx, params)
	if err != nil {
		return nil, err
	}

	result := make([]LeaveRecord, len(leaveRecords))
	for i := range leaveRecords {
		l := &leaveRecords[i]
		coverMemberID := ""
		if l.CoverMemberID.Valid {
			coverMemberID = l.CoverMemberID.String
		}
		sourceProposalID := ""
		if l.SourceProposalID.Valid {
			sourceProposalID = l.SourceProposalID.String
		}
		result[i] = LeaveRecord{
			ID:               l.ID,
			MemberID:         l.MemberID,
			StartDate:        l.StartDate,
			EndDate:          l.EndDate,
			CoverMemberID:    coverMemberID,
			Status:           l.Status,
			LeaveType:        l.LeaveType,
			SourceProposalID: sourceProposalID,
			CreatedAt:        l.CreatedAt.Time,
		}
	}
	return result, nil
}

func (db *DB) UpdateLeaveStatus(ctx context.Context, leaveID, status string) error {
	params := sqlc.UpdateLeaveStatusParams{
		Status: status,
		ID:     leaveID,
	}
	return db.queries.UpdateLeaveStatus(ctx, params)
}

func (db *DB) GetLeaveByID(ctx context.Context, leaveID string) (*LeaveRecord, error) {
	leave, err := db.queries.GetLeaveByID(ctx, leaveID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrLeaveNotFound
		}
		return nil, err
	}

	coverMemberID := ""
	if leave.CoverMemberID.Valid {
		coverMemberID = leave.CoverMemberID.String
	}
	return &LeaveRecord{
		ID:            leave.ID,
		MemberID:      leave.MemberID,
		StartDate:     leave.StartDate,
		EndDate:       leave.EndDate,
		CoverMemberID: coverMemberID,
		Status:        leave.Status,
		LeaveType:     leave.LeaveType,
		CreatedAt:     leave.CreatedAt.Time,
	}, nil
}

// GetLeaveRecords retrieves all leave records (optionally filtered by status).
func (db *DB) GetLeaveRecords(ctx context.Context, statusFilter ...string) ([]LeaveRecord, error) {
	params := sqlc.GetLeaveRecordsParams{
		Status:  "",
		Column2: "",
	}
	if len(statusFilter) > 0 {
		params.Status = statusFilter[0]
		params.Column2 = statusFilter[0]
	}

	leaveRecords, err := db.queries.GetLeaveRecords(ctx, params)
	if err != nil {
		return nil, err
	}

	result := make([]LeaveRecord, len(leaveRecords))
	for i := range leaveRecords {
		l := &leaveRecords[i]
		coverMemberID := ""
		if l.CoverMemberID.Valid {
			coverMemberID = l.CoverMemberID.String
		}
		result[i] = LeaveRecord{
			ID:            l.ID,
			MemberID:      l.MemberID,
			StartDate:     l.StartDate,
			EndDate:       l.EndDate,
			CoverMemberID: coverMemberID,
			Status:        l.Status,
			LeaveType:     l.LeaveType,
			CreatedAt:     l.CreatedAt.Time,
		}
	}
	return result, nil
}

// GetLeaveRecordsByMember returns one member's leave records.
//
// The member-scoped pages read the whole table and kept one member's
// rows in Go, which cost a full scan on every page load.
func (db *DB) GetLeaveRecordsByMember(ctx context.Context, memberID string) ([]LeaveRecord, error) {
	rows, err := db.queries.GetLeaveRecordsByMember(ctx, memberID)
	if err != nil {
		return nil, err
	}
	result := make([]LeaveRecord, len(rows))
	for i := range rows {
		l := &rows[i]
		coverMemberID := ""
		if l.CoverMemberID.Valid {
			coverMemberID = l.CoverMemberID.String
		}
		sourceProposalID := ""
		if l.SourceProposalID.Valid {
			sourceProposalID = l.SourceProposalID.String
		}
		filedBy := ""
		if l.FiledBy.Valid {
			filedBy = l.FiledBy.String
		}
		result[i] = LeaveRecord{
			ID:               l.ID,
			MemberID:         l.MemberID,
			StartDate:        l.StartDate,
			EndDate:          l.EndDate,
			CoverMemberID:    coverMemberID,
			Status:           l.Status,
			LeaveType:        l.LeaveType,
			SourceProposalID: sourceProposalID,
			FiledBy:          filedBy,
			CreatedAt:        l.CreatedAt.Time,
		}
	}
	return result, nil
}

// GetLeaveRecordsInRange retrieves the leave records whose date range
// overlaps [startDate, endDate], ordered by start date.
func (db *DB) GetLeaveRecordsInRange(ctx context.Context, startDate, endDate string) ([]LeaveRecord, error) {
	startTime, endTime, err := parseLeaveDates(startDate, endDate)
	if err != nil {
		return nil, err
	}

	leaveRecords, err := db.queries.GetLeaveRecordsInRange(ctx, sqlc.GetLeaveRecordsInRangeParams{
		StartDate: startTime,
		EndDate:   endTime,
	})
	if err != nil {
		return nil, err
	}

	result := make([]LeaveRecord, len(leaveRecords))
	for i := range leaveRecords {
		l := &leaveRecords[i]
		coverMemberID := ""
		if l.CoverMemberID.Valid {
			coverMemberID = l.CoverMemberID.String
		}
		result[i] = LeaveRecord{
			ID:            l.ID,
			MemberID:      l.MemberID,
			StartDate:     l.StartDate,
			EndDate:       l.EndDate,
			CoverMemberID: coverMemberID,
			Status:        l.Status,
			LeaveType:     l.LeaveType,
			CreatedAt:     l.CreatedAt.Time,
		}
	}
	return result, nil
}

// parseLeaveDates parses and validates leave date strings.
func parseLeaveDates(startDate, endDate string) (time.Time, time.Time, error) {
	startTime, err := time.Parse("2006-01-02", startDate)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	endTime, err := time.Parse("2006-01-02", endDate)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}

	// Validate date ordering
	if endTime.Before(startTime) {
		return time.Time{}, time.Time{}, errors.New("endDate must be on or after startDate")
	}

	return startTime, endTime, nil
}

func (db *DB) UpdateLeaveRecord(ctx context.Context, leaveID, memberID, startDate, endDate, status, leaveType string) error {
	if leaveID == "" || memberID == "" || startDate == "" || endDate == "" || status == "" {
		return errors.New("leaveID, memberID, startDate, endDate, and status are required")
	}

	// Same default-to-leave policy as CreateLeaveRecord. The CHECK
	// constraint would reject an invalid value at INSERT/UPDATE time,
	// but coercing at the boundary keeps error messages actionable.
	if !IsValidLeaveType(leaveType) {
		leaveType = LeaveTypeLeave
	}

	// Verify member exists
	_, err := db.queries.GetMemberByID(ctx, memberID)
	if err != nil {
		return errors.New("member not found")
	}

	// Parse and validate dates
	startTime, endTime, err := parseLeaveDates(startDate, endDate)
	if err != nil {
		return err
	}

	params := sqlc.UpdateLeaveRecordParams{
		MemberID:  memberID,
		StartDate: startTime,
		EndDate:   endTime,
		Status:    status,
		LeaveType: leaveType,
		ID:        leaveID,
	}

	params.Status = reopenStatusIfFuture(status, endTime)

	return db.queries.UpdateLeaveRecord(ctx, params)
}

// reopenStatusIfFuture returns the status a leave carries after an
// edit.
//
// A completed leave that the edit moves into the future is an absence
// again: the rota still names the member for those days, so a cover
// must be assigned. Keeping it completed would leave the day
// uncovered with nobody to say so. An edit that leaves the leave in
// the past keeps it completed.
func reopenStatusIfFuture(status string, endTime time.Time) string {
	today := time.Now().UTC().Truncate(hoursPerDay * time.Hour)
	if status == LeaveStatusCompleted && !endTime.Before(today) {
		return LeaveStatusPending
	}
	return status
}

func (db *DB) DeleteLeaveRecord(ctx context.Context, leaveID string) error {
	if leaveID == "" {
		return errors.New("leaveID cannot be empty")
	}

	return db.queries.DeleteLeaveRecord(ctx, leaveID)
}

// hoursPerDay is the number of hours in a day.
const hoursPerDay = 24

// leaveRetentionDays is how long a finished leave record is kept.
//
// The cleanup used to delete every leave whose end date had passed,
// so "who was away last Tuesday?" had no answer: the record was gone
// the morning after it ended. A quarter of history is what a rota is
// for.
const leaveRetentionDays = 90

// LeaveStatusCompleted is the status a finished leave carries. A
// completed leave is not an absence any more: the engine must not
// keep assigning covers for it, and the queries that ask "who is
// away" must not report it. The row itself stays — it is the record
// of who was away, and when.
const LeaveStatusCompleted = "completed"

// LeaveStatusPending is the status a leave carries while it waits
// for a cover. An edit that moves a leave into the future puts it
// back to this: the engine assigns the cover and sets it to
// "assigned".
const LeaveStatusPending = "pending"

// CompleteEndedLeaveRecords marks the absences that have ended as
// completed.
//
// The rows stay: they are the record of who was away, and when. Only
// the status changes, so the engine stops treating a finished
// absence as one that still needs a cover.
func (db *DB) CompleteEndedLeaveRecords(ctx context.Context) error {
	today := time.Now().UTC().Truncate(hoursPerDay * time.Hour)
	return db.queries.CompleteEndedLeaveRecords(ctx, sqlc.CompleteEndedLeaveRecordsParams{
		Status:  LeaveStatusCompleted,
		EndDate: today,
	})
}

// DeleteExpiredLeaveRecords removes leave records that ended before
// the retention window.
//
// The rows are kept until then, not deleted: the dashboard shows who
// was away, and the calendar feed still carries the absence.
func (db *DB) DeleteExpiredLeaveRecords(ctx context.Context) error {
	cutoff := time.Now().UTC().Truncate(hoursPerDay*time.Hour).AddDate(0, 0, -leaveRetentionDays)
	return db.queries.DeleteExpiredLeaveRecords(ctx, cutoff)
}
