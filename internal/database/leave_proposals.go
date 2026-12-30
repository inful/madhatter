package database

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/ncruces/go-sqlite3"
)

// The leave proposal lifecycle. A proposal is the intent stage: an
// employee has asked for a date range and an admin has not decided yet.
// The closed set is enforced by the DB CHECK constraint (migration
// 000032); the constants below let handlers reject bad values before
// they reach the driver.
const (
	LeaveProposalStatusProposed  = "proposed"
	LeaveProposalStatusApproved  = "approved"
	LeaveProposalStatusDenied    = "denied"
	LeaveProposalStatusCancelled = "cancelled"
)

// Sentinel errors for the proposal lifecycle. Handlers map them onto
// HTTP statuses: a missing proposal is 404, a state conflict or an
// overlap is 409.
var (
	// ErrLeaveProposalNotFound is returned when no proposal has the
	// requested id.
	ErrLeaveProposalNotFound = errors.New("leave proposal not found")

	// ErrLeaveProposalStateConflict is returned when a transition does
	// not match the row's current status — the proposal was already
	// decided, or the update raced another decision.
	ErrLeaveProposalStateConflict = errors.New("leave proposal state conflict")

	// ErrLeaveOverlap is returned when the member already has leave
	// covering the requested range.
	ErrLeaveOverlap = errors.New("overlapping leave")

	// ErrDatabaseBusy is returned when SQLite could not take the
	// write lock — another process is writing. Two admins deciding
	// the same request at the same moment hits this; it is a
	// conflict to show the admin, not a server error.
	ErrDatabaseBusy = errors.New("database is busy")
)

// LeaveProposal is the application-level proposal shape. Dates are
// strings ("2006-01-02") so the web layer can carry them straight
// from the form; the wrapper converts from sqlc's time.Time.
type LeaveProposal struct {
	ID        string `json:"id"`
	MemberID  string `json:"member_id"`
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
	LeaveType string `json:"leave_type"`
	Status    string `json:"status"`
	// CreatedBy is the user id of the session member who filed the
	// request. An admin can file one for another member, so the
	// request row has to say who did it.
	CreatedBy    string `json:"created_by"`
	DecidedBy    string `json:"decided_by"`
	DecidedAt    string `json:"decided_at"`
	DenialReason string `json:"denial_reason"`
	CreatedAt    string `json:"created_at"`
}

// proposalDateFormat is the string form the proposal model uses for
// its date columns.
const proposalDateFormat = "2006-01-02"

// CreateLeaveProposal stores a new proposal. The status defaults to
// 'proposed'; the leave type defaults to plain leave, mirroring
// CreateLeaveRecord's boundary coercion.
func (db *DB) CreateLeaveProposal(ctx context.Context, p LeaveProposal) (string, error) {
	if p.MemberID == "" || p.StartDate == "" || p.EndDate == "" {
		return "", errors.New("memberID, startDate, and endDate are required")
	}

	if !IsValidLeaveType(p.LeaveType) {
		p.LeaveType = LeaveTypeLeave
	}
	if p.Status == "" {
		p.Status = LeaveProposalStatusProposed
	}

	// A member that is not on file is the caller's mistake; a broken
	// database is not, and the two must not look the same.
	if _, err := db.queries.GetMemberByID(ctx, p.MemberID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrMemberNotFound
		}
		return "", err
	}

	startTime, endTime, err := parseLeaveDates(p.StartDate, p.EndDate)
	if err != nil {
		return "", err
	}

	id := uuid.New().String()
	params := sqlc.CreateLeaveProposalParams{
		ID:        id,
		MemberID:  p.MemberID,
		StartDate: startTime,
		EndDate:   endTime,
		LeaveType: p.LeaveType,
		Status:    p.Status,
		CreatedBy: nullableString(p.CreatedBy),
	}

	if _, err := db.queries.CreateLeaveProposal(ctx, params); err != nil {
		return "", err
	}
	return id, nil
}

// DeleteOldDecidedLeaveProposals removes the decided requests that
// have outlived the absence they produced.
//
// The request history used to be kept for ever: at twenty people
// filing two requests a year that is forty rows a year, never
// removed, so the table grew without bound. The absence a request
// produced is deleted 90 days after it ends, so the request outlived
// the absence and the two histories disagreed about what "past" meant.
//
// A request whose leave is still on file is kept: the leave row points
// at it, and deleting the request would leave the absence without its
// author. A request still waiting for a decision is kept whatever its
// date.
func (db *DB) DeleteOldDecidedLeaveProposals(ctx context.Context, cutoff time.Time) error {
	_, err := db.queries.DeleteOldDecidedLeaveProposals(ctx, cutoff)
	return err
}

// HasAnyLeaveProposal reports whether any request exists at all.
//
// The dashboard's "has the team got going yet" check needs to know
// whether there is one, and the table is never purged: loading every
// proposal to find out was a full scan on every page load.
func (db *DB) HasAnyLeaveProposal(ctx context.Context) (bool, error) {
	found, err := db.queries.HasAnyLeaveProposal(ctx)
	if err != nil {
		return false, err
	}
	return found != 0, nil
}

// GetLeaveProposal loads one proposal by id.
func (db *DB) GetLeaveProposal(ctx context.Context, id string) (*LeaveProposal, error) {
	row, err := db.queries.GetLeaveProposal(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrLeaveProposalNotFound
		}
		return nil, err
	}
	return leaveProposalFromSQLC(row), nil
}

// ListLeaveProposals returns every request, newest first: whoever
// asked for it and whatever the decision was.
func (db *DB) ListLeaveProposals(ctx context.Context) ([]LeaveProposal, error) {
	rows, err := db.queries.ListLeaveProposals(ctx)
	if err != nil {
		return nil, err
	}
	return leaveProposalsFromSQLC(rows), nil
}

// ListLeaveProposalsSince returns the requests that start on the
// given date or later, newest first.
//
// The requests page grows with the team: at twenty people filing two
// requests a year that is forty rows a year, and nothing ever
// removes them. The page shows the recent ones; the older ones are
// reachable with a different start date.
func (db *DB) ListLeaveProposalsSince(ctx context.Context, since string) ([]LeaveProposal, error) {
	sinceTime, _, err := parseLeaveDates(since, since)
	if err != nil {
		return nil, err
	}

	rows, err := db.queries.ListLeaveProposalsSince(ctx, sinceTime)
	if err != nil {
		return nil, err
	}
	return leaveProposalsFromSQLC(rows), nil
}

// ListLeaveProposalsByStatus returns the proposals with the given
// status, ordered by start date.
//
// The status is matched exactly. An earlier version also accepted an
// empty status for "all of them", but that made the query plan a full
// table scan instead of an index seek, because SQLite cannot use the
// (status, start_date) index when the status column is an OR.
func (db *DB) ListLeaveProposalsByStatus(ctx context.Context, status string) ([]LeaveProposal, error) {
	rows, err := db.queries.ListLeaveProposalsByStatus(ctx, status)
	if err != nil {
		return nil, err
	}
	return leaveProposalsFromSQLC(rows), nil
}

// ListLeaveProposalsByMember returns the member's own requests,
// oldest first.
func (db *DB) ListLeaveProposalsByMember(ctx context.Context, memberID string) ([]LeaveProposal, error) {
	rows, err := db.queries.ListLeaveProposalsByMember(ctx, memberID)
	if err != nil {
		return nil, err
	}
	return leaveProposalsFromSQLC(rows), nil
}

// CountLeaveProposalsByStatus returns how many proposals carry the
// given status.
//
// The menu badge needs the size of the approval queue, not its
// contents: loading every proposed row to print a number is N times
// the work for no extra information.
func (db *DB) CountLeaveProposalsByStatus(ctx context.Context, status string) (int64, error) {
	return db.queries.CountLeaveProposalsByStatus(ctx, status)
}

// ListLeaveProposalsInRange returns the proposals whose date range
// overlaps [startDate, endDate] and whose status is the given one.
//
// The status is matched exactly: an empty status matches no
// proposal, not every proposal. The only caller asks for the
// "proposed" ones, so the rule has never bitten — but a caller that
// passed an empty status would silently get an empty list.
func (db *DB) ListLeaveProposalsInRange(ctx context.Context, status, startDate, endDate string) ([]LeaveProposal, error) {
	startTime, endTime, err := parseLeaveDates(startDate, endDate)
	if err != nil {
		return nil, err
	}

	rows, err := db.queries.ListLeaveProposalsInRange(ctx, sqlc.ListLeaveProposalsInRangeParams{
		StartDate: startTime,
		EndDate:   endTime,
		Status:    status,
	})
	if err != nil {
		return nil, err
	}
	return leaveProposalsFromSQLC(rows), nil
}

// TransitionLeaveProposal moves a proposal from one status to another.
// The update is conditional on the current status, so two admins
// deciding the same proposal cannot both win: the loser gets
// ErrLeaveProposalStateConflict and the row is untouched.
func (db *DB) TransitionLeaveProposal(ctx context.Context, id, fromStatus, toStatus, decidedBy, denialReason string) error {
	if id == "" || fromStatus == "" || toStatus == "" {
		return errors.New("id, fromStatus, and toStatus are required")
	}

	result, err := db.queries.TransitionLeaveProposal(ctx, sqlc.TransitionLeaveProposalParams{
		Status:       toStatus,
		DecidedBy:    nullableString(decidedBy),
		DecidedAt:    sql.NullTime{Time: time.Now().UTC(), Valid: true},
		DenialReason: nullableString(denialReason),
		ID:           id,
		Status_2:     fromStatus,
	})
	if err != nil {
		return err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrLeaveProposalStateConflict
	}
	return nil
}

// HasOverlappingLeaveProposal reports whether the member already has a
// pending proposal covering the range. Abutting ranges do not overlap.
func (db *DB) HasOverlappingLeaveProposal(ctx context.Context, memberID, startDate, endDate string) (bool, error) {
	startTime, endTime, err := parseLeaveDates(startDate, endDate)
	if err != nil {
		return false, err
	}

	found, err := db.queries.HasOverlappingLeaveProposal(ctx, sqlc.HasOverlappingLeaveProposalParams{
		MemberID:  memberID,
		StartDate: startTime,
		EndDate:   endTime,
	})
	if err != nil {
		return false, err
	}
	return found > 0, nil
}

// HasOverlappingLeave reports whether the member already has leave
// covering the range. Abutting ranges do not overlap.
func (db *DB) HasOverlappingLeave(ctx context.Context, memberID, startDate, endDate string) (bool, error) {
	return db.HasOverlappingLeaveExcluding(ctx, memberID, startDate, endDate, "")
}

// HasOverlappingLeaveExcluding reports whether the member has leave
// covering the range, ignoring the row with excludeID.
//
// The edit path moves a leave that already exists: the row would
// overlap itself, so every edit would be refused without the
// exclusion. An empty excludeID excludes nothing.
func (db *DB) HasOverlappingLeaveExcluding(ctx context.Context, memberID, startDate, endDate, excludeID string) (bool, error) {
	startTime, endTime, err := parseLeaveDates(startDate, endDate)
	if err != nil {
		return false, err
	}

	found, err := db.queries.HasOverlappingLeaveExcluding(ctx, sqlc.HasOverlappingLeaveExcludingParams{
		MemberID:  memberID,
		ExcludeID: excludeID,
		StartDate: startTime,
		EndDate:   endTime,
	})
	if err != nil {
		return false, err
	}
	return found > 0, nil
}

// ApproveLeaveProposal approves a proposal and materializes it as
// leave in one transaction: the leave row is written with the proposal
// as its source, and the proposal is flipped to 'approved'. Either both
// happen or neither does.
//
// The overlap check runs inside the transaction, so two approvals
// racing for the same member cannot both create leave.
func (db *DB) ApproveLeaveProposal(ctx context.Context, proposalID, adminUserID string) (string, error) {
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	leaveID, err := db.approveLeaveProposalTx(ctx, db.queries.WithTx(tx), proposalID, adminUserID)
	if err != nil {
		return "", translateBusy(err)
	}

	if err := tx.Commit(); err != nil {
		return "", translateBusy(err)
	}
	return leaveID, nil
}

// translateBusy maps SQLite's "database is locked" onto
// ErrDatabaseBusy, so the caller can treat it as a conflict.
func translateBusy(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sqlite3.BUSY) {
		return ErrDatabaseBusy
	}
	return err
}

// approveLeaveProposalTx performs the transactional half of
// ApproveLeaveProposal against the transaction's queries.
func (db *DB) approveLeaveProposalTx(ctx context.Context, q *sqlc.Queries, proposalID, adminUserID string) (string, error) {
	row, err := q.GetLeaveProposal(ctx, proposalID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrLeaveProposalNotFound
		}
		return "", err
	}
	if row.Status != LeaveProposalStatusProposed {
		return "", ErrLeaveProposalStateConflict
	}

	overlap, err := q.HasOverlappingLeave(ctx, sqlc.HasOverlappingLeaveParams{
		MemberID:  row.MemberID,
		StartDate: row.StartDate,
		EndDate:   row.EndDate,
	})
	if err != nil {
		return "", err
	}
	if overlap > 0 {
		return "", ErrLeaveOverlap
	}

	// The conditional update is the atomic gate: two admins
	// approving the same request cannot both win, and the loser is
	// told so (409) without ever attempting the insert.
	result, err := q.TransitionLeaveProposal(ctx, sqlc.TransitionLeaveProposalParams{
		Status:       LeaveProposalStatusApproved,
		DecidedBy:    nullableString(adminUserID),
		DecidedAt:    sql.NullTime{Time: time.Now().UTC(), Valid: true},
		DenialReason: sql.NullString{},
		ID:           proposalID,
		Status_2:     LeaveProposalStatusProposed,
	})
	if err != nil {
		return "", err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if affected == 0 {
		return "", ErrLeaveProposalStateConflict
	}

	// The leave row is written after the gate. If it fails, the
	// transaction rolls back and the request stays undecided.
	leaveID := uuid.New().String()
	if _, err = q.CreateLeaveRecord(ctx, sqlc.CreateLeaveRecordParams{
		ID:               leaveID,
		MemberID:         row.MemberID,
		StartDate:        row.StartDate,
		EndDate:          row.EndDate,
		LeaveType:        row.LeaveType,
		SourceProposalID: sql.NullString{String: proposalID, Valid: true},
		// The proposer filed the request, so the proposer filed the
		// absence the approval created.
		FiledBy: row.CreatedBy,
	}); err != nil {
		return "", err
	}

	return leaveID, nil
}

// leaveProposalFromSQLC converts one sqlc row into the application
// shape.
func leaveProposalFromSQLC(row sqlc.LeaveProposal) *LeaveProposal {
	return &LeaveProposal{
		ID:           row.ID,
		MemberID:     row.MemberID,
		StartDate:    row.StartDate.Format(proposalDateFormat),
		EndDate:      row.EndDate.Format(proposalDateFormat),
		LeaveType:    row.LeaveType,
		Status:       row.Status,
		CreatedBy:    row.CreatedBy.String,
		DecidedBy:    row.DecidedBy.String,
		DecidedAt:    nullTimeString(row.DecidedAt),
		DenialReason: row.DenialReason.String,
		CreatedAt:    nullTimeString(row.CreatedAt),
	}
}

// leaveProposalsFromSQLC converts a slice of sqlc rows.
func leaveProposalsFromSQLC(rows []sqlc.LeaveProposal) []LeaveProposal {
	out := make([]LeaveProposal, 0, len(rows))
	for i := range rows {
		out = append(out, *leaveProposalFromSQLC(rows[i]))
	}
	return out
}

// nullableString wraps a string as a nullable column value. An empty
// string is stored as NULL so the model reads back an empty string
// either way.
func nullableString(v string) sql.NullString {
	return sql.NullString{String: v, Valid: v != ""}
}

// nullTimeString renders a nullable timestamp as an RFC3339 string,
// empty when the column is NULL.
func nullTimeString(t sql.NullTime) string {
	if !t.Valid {
		return ""
	}
	return t.Time.UTC().Format(time.RFC3339)
}
