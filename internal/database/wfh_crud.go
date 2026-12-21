package database

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/dates"
)

// CreateWFHRequest creates a new pending WFH request for the given member on the given date.
func (db *DB) CreateWFHRequest(ctx context.Context, memberID, date string) (*WFHRequest, error) {
	if memberID == "" || date == "" {
		return nil, errors.New("memberID and date are required")
	}

	// Validate the date is today or in the future.
	dateTime, err := time.Parse("2006-01-02", date)
	if err != nil {
		return nil, ErrWFHInvalidDate
	}

	// The member must exist, and a member cannot request a day their
	// contract already covers: the ad-hoc row would take the date away
	// from the materializer — the contractual row would never be
	// created — and the day could still be denied, costing the member
	// an agreed WFH day.
	if cErr := db.rejectContractualDay(ctx, memberID, dateTime); cErr != nil {
		return nil, cErr
	}

	if vErr := db.validateRequestDate(dateTime); vErr != nil {
		return nil, vErr
	}

	id := uuid.New().String()
	_, err = db.queries.CreateWFHRequest(ctx, sqlc.CreateWFHRequestParams{
		ID:       id,
		MemberID: memberID,
		Date:     dateTime,
	})
	if err != nil {
		// SQLite UNIQUE constraint violation. If the colliding row is one
		// the user owns (a previous cancel, or a self-withdrawal), resurrect
		// it in place — the user is allowed to change their mind. Any other
		// status (pending, approved, denied, admin-withdrawn) keeps the
		// existing "already exists" semantics.
		if isUniqueConstraintError(err) {
			return db.resurrectOrDuplicate(ctx, memberID, dateTime)
		}
		return nil, err
	}

	row, err := db.queries.GetWFHRequestByID(ctx, id)
	if err != nil {
		return nil, err
	}
	result := wfhFromSQLC(row)
	return &result, nil
}

// rejectContractualDay refuses a request for a date the member's own
// contract already covers as a recurring WFH day.
//
// The materializer creates the contractual row; an ad-hoc request for
// the same date would take the date away from it (the materializer
// skips a date that already has any row), and the day could then be
// denied at settlement — so the member would lose an agreed WFH day.
//
// Returns ErrWFHMemberNotFound when the member does not exist.
func (db *DB) rejectContractualDay(ctx context.Context, memberID string, dateTime time.Time) error {
	member, err := db.GetMemberByID(ctx, memberID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrWFHMemberNotFound
		}
		return err
	}
	if member.IsRecurringWFHOn(dateTime) {
		return ErrWFHRecurringContractDay
	}
	return nil
}

// validateRequestDate enforces the data-layer invariants that hold for
// any WFH request, fresh or resurrected: the date must not be in the
// past (the day has already been lived), must not be a holiday (no
// on-site capacity to consume on non-working days) and must not be a
// weekend (the same reason — nobody is in the office). Shared between
// the INSERT path in CreateWFHRequest and the resurrect path so a row
// that's resurrected after time has passed is rejected for the same
// reasons a fresh request would be.
//
// The past check comes first: a day that is gone is refused whatever
// else it is, and the reason that reaches the user is the one that
// matters.
func (db *DB) validateRequestDate(dateTime time.Time) error {
	nowUTC := time.Now().UTC()
	today := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	if dateTime.Before(today) {
		return ErrWFHDatePassed
	}

	// Reject holidays: a WFH on a non-working day is meaningless — there's no
	// on-site capacity to consume and no presence to track. Fail fast at the
	// data layer so the invariant is enforced regardless of the caller.
	if db.IsHoliday(dateTime) {
		return ErrWFHOnHoliday
	}

	// Reject weekends for the same reason: the picker, the leave-conflict
	// path and the leave guidance all skip weekends, so a weekend request
	// was the only WFH path that did not agree.
	if dates.IsWeekend(dateTime) {
		return ErrWFHOnWeekend
	}
	return nil
}

// resurrectOrDuplicate handles the UNIQUE-constraint path inside
// CreateWFHRequest. If the existing row for (member, date) is in a state
// the user owns — 'cancelled' or self-withdrawn ('withdrawn' with
// withdrawn_by IS NULL) — flip it back to 'pending' and clear the audit
// fields (plus is_recurring, so a self-withdrawn recurring day is treated
// as an ad-hoc request rather than getting stuck in pending with neither
// settlement nor the materializer able to advance it). The user can then
// re-request after changing their mind. Any other status (pending,
// approved, denied, admin-withdrawn) surfaces the existing
// ErrWFHDuplicateRequest: admin withdrawals are intentionally not
// resurrectable because they represent an admin's decision the user
// should not be able to override by re-requesting.
func (db *DB) resurrectOrDuplicate(ctx context.Context, memberID string, dateTime time.Time) (*WFHRequest, error) {
	// Re-run the data-layer invariants: the date may have moved into the
	// past, or been added to the holiday set, between the original
	// cancel/withdraw and the re-request. A resurrected row that fails
	// these checks leaves the user with a pending request for an invalid
	// date — the same state a fresh insert would reject.
	if err := db.validateRequestDate(dateTime); err != nil {
		return nil, err
	}

	existing, err := db.queries.GetWFHRequestByMemberAndDate(ctx, sqlc.GetWFHRequestByMemberAndDateParams{
		MemberID:  memberID,
		Julianday: dateTime,
	})
	if err != nil {
		// Lookup failure (DB error or, in a race, no row) — preserve the
		// original caller-visible behavior: a duplicate insert surfaced
		// as "already exists".
		return nil, ErrWFHDuplicateRequest
	}
	if !isUserResurrectable(existing.Status, existing.WithdrawnBy) {
		return nil, ErrWFHDuplicateRequest
	}
	res, err := db.queries.ResurrectWFHRequest(ctx, existing.ID)
	if err != nil {
		return nil, err
	}
	// The SQL has a defensive status guard so a concurrent change to the
	// row between the SELECT and the UPDATE will leave it untouched. In
	// that case 0 rows are affected; treat the same as a non-resurrectable
	// duplicate rather than silently returning the un-resurrected row.
	rows, raErr := res.RowsAffected()
	if raErr != nil {
		return nil, raErr
	}
	if rows == 0 {
		return nil, ErrWFHDuplicateRequest
	}
	return db.GetWFHRequestByID(ctx, existing.ID)
}

// isUserResurrectable reports whether a row in the given status (with the
// given withdrawn_by value) is eligible to be resurrected by the owning
// user. Cancelled rows and self-withdrawn rows (no recorded actor) are
// user-owned and resurrectable; everything else is a final decision the
// user should not be able to override.
func isUserResurrectable(status string, withdrawnBy sql.NullString) bool {
	switch status {
	case WFHStatusCancelled:
		return true
	case WFHStatusWithdrawn:
		return !withdrawnBy.Valid
	default:
		return false
	}
}

// GetWFHRequestByID retrieves a WFH request by its ID.
func (db *DB) GetWFHRequestByID(ctx context.Context, id string) (*WFHRequest, error) {
	row, err := db.queries.GetWFHRequestByID(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrWFHNotFound
		}
		return nil, err
	}
	result := wfhFromSQLC(row)
	return &result, nil
}

// GetWFHRequestByMemberAndDate retrieves the WFH row for a
// specific member on a specific date. Used by the admin
// reassign flow (step 16) to fetch the just-inserted
// replacement row so the notifier can emit the right
// RequestID. Returns nil + ErrWFHNotFound when no row exists
// for (member, date) — the admin reassign handler treats
// that as a non-fatal warning since the cap is still met.
func (db *DB) GetWFHRequestByMemberAndDate(ctx context.Context, memberID, date string) (*WFHRequest, error) {
	dateTime, err := time.Parse("2006-01-02", date)
	if err != nil {
		return nil, ErrWFHInvalidDate
	}
	row, err := db.queries.GetWFHRequestByMemberAndDate(ctx, sqlc.GetWFHRequestByMemberAndDateParams{
		MemberID:  memberID,
		Julianday: dateTime,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrWFHNotFound
		}
		return nil, err
	}
	result := wfhFromSQLC(row)
	return &result, nil
}

// GetWFHRequestsByDateRange returns the requests whose date falls
// in [start, end]. The dashboard needs the whole window in one go:
// asking for one date at a time meant a query per day of the matrix.
func (db *DB) GetWFHRequestsByDateRange(ctx context.Context, start, end string) ([]WFHRequest, error) {
	startTime, err := time.Parse("2006-01-02", start)
	if err != nil {
		return nil, ErrWFHInvalidDate
	}
	endTime, err := time.Parse("2006-01-02", end)
	if err != nil {
		return nil, ErrWFHInvalidDate
	}
	rows, err := db.queries.GetWFHRequestsByDateRange(ctx, sqlc.GetWFHRequestsByDateRangeParams{
		Julianday:   startTime,
		Julianday_2: endTime,
	})
	if err != nil {
		return nil, err
	}
	result := make([]WFHRequest, len(rows))
	for i := range rows {
		result[i] = wfhFromSQLC(rows[i])
	}
	return result, nil
}

func (db *DB) GetWFHRequestsByDate(ctx context.Context, date string) ([]WFHRequest, error) {
	dateTime, err := time.Parse("2006-01-02", date)
	if err != nil {
		return nil, ErrWFHInvalidDate
	}
	rows, err := db.queries.GetWFHRequestsByDate(ctx, dateTime)
	if err != nil {
		return nil, err
	}
	result := make([]WFHRequest, len(rows))
	for i := range rows {
		result[i] = wfhFromSQLC(rows[i])
	}
	return result, nil
}

// GetWFHRequestsByDateAndStatus returns WFH requests for a date filtered by status.
func (db *DB) GetWFHRequestsByDateAndStatus(ctx context.Context, date, status string) ([]WFHRequest, error) {
	dateTime, err := time.Parse("2006-01-02", date)
	if err != nil {
		return nil, ErrWFHInvalidDate
	}
	rows, err := db.queries.GetWFHRequestsByDateAndStatus(ctx, sqlc.GetWFHRequestsByDateAndStatusParams{
		Julianday: dateTime,
		Status:    status,
	})
	if err != nil {
		return nil, err
	}
	result := make([]WFHRequest, len(rows))
	for i := range rows {
		result[i] = wfhFromSQLC(rows[i])
	}
	return result, nil
}

// GetApprovedWFHRequestsInRange returns the approved WFH rows whose
// date falls inside [startDate, endDate]. The leave guidance uses it
// to work out who is actually on site on a given day.
func (db *DB) GetApprovedWFHRequestsInRange(ctx context.Context, startDate, endDate string) ([]WFHRequest, error) {
	startTime, err := time.Parse("2006-01-02", startDate)
	if err != nil {
		return nil, ErrWFHInvalidDate
	}
	endTime, err := time.Parse("2006-01-02", endDate)
	if err != nil {
		return nil, ErrWFHInvalidDate
	}

	rows, err := db.queries.GetApprovedWFHRequestsInRange(ctx, sqlc.GetApprovedWFHRequestsInRangeParams{
		StartDate: startTime,
		EndDate:   endTime,
	})
	if err != nil {
		return nil, err
	}

	result := make([]WFHRequest, len(rows))
	for i := range rows {
		result[i] = wfhFromSQLC(rows[i])
	}
	return result, nil
}

// GetApprovedWFHRequestsByDateOrderedBySettled returns the approved
// WFH rows for a date, most recently settled first. The leave
// approval path uses that order to free the newest grant first.
func (db *DB) GetApprovedWFHRequestsByDateOrderedBySettled(ctx context.Context, date string) ([]WFHRequest, error) {
	dateTime, err := time.Parse("2006-01-02", date)
	if err != nil {
		return nil, ErrWFHInvalidDate
	}

	rows, err := db.queries.GetApprovedWFHRequestsByDateOrderedBySettled(ctx, sqlc.GetApprovedWFHRequestsByDateOrderedBySettledParams{
		Status:    WFHStatusApproved,
		Julianday: dateTime,
	})
	if err != nil {
		return nil, err
	}

	result := make([]WFHRequest, len(rows))
	for i := range rows {
		result[i] = wfhFromSQLC(rows[i])
	}
	return result, nil
}

// GetUpcomingWFHForMember returns the member's future approved
// WFH rows within the lookahead window. The per-member calendar
// feed uses this to render WFH days as separate VEVENTs alongside
// HAT assignments (so the subscriber sees "WFH: Alice" on the
// day instead of having to consult the dashboard). Pending /
// denied / withdrawn rows are excluded — only confirmed WFH days
// show on the calendar. is_admin_marked is included so the
// alt-desc can flag admin overrides distinctly.
func (db *DB) GetUpcomingWFHForMember(ctx context.Context, memberID string, lookaheadDays int) ([]WFHRequest, error) {
	rows, err := db.queries.GetUpcomingWFHForMember(ctx, sqlc.GetUpcomingWFHForMemberParams{
		MemberID: memberID,
		Column2:  sql.NullString{String: strconv.Itoa(lookaheadDays), Valid: true},
	})
	if err != nil {
		return nil, err
	}
	result := make([]WFHRequest, len(rows))
	for i := range rows {
		result[i] = wfhFromSQLC(rows[i])
	}
	return result, nil
}

// GetWFHRequestsByMember returns all WFH requests for a team member.
func (db *DB) GetWFHRequestsByMember(ctx context.Context, memberID string) ([]WFHRequest, error) {
	rows, err := db.queries.GetWFHRequestsByMember(ctx, memberID)
	if err != nil {
		return nil, err
	}
	result := make([]WFHRequest, len(rows))
	for i := range rows {
		result[i] = wfhFromSQLC(rows[i])
	}
	return result, nil
}

// GetWFHRequestsUsedInPeriod returns the WFH requests (pending + approved) for a member within a period.
func (db *DB) GetWFHRequestsUsedInPeriod(ctx context.Context, memberID, periodStart, periodEnd string) ([]WFHRequest, error) {
	start, err := time.Parse("2006-01-02", periodStart)
	if err != nil {
		return nil, ErrWFHInvalidDate
	}
	end, err := time.Parse("2006-01-02", periodEnd)
	if err != nil {
		return nil, ErrWFHInvalidDate
	}
	rows, err := db.queries.GetWFHRequestsByMemberAndPeriod(ctx, sqlc.GetWFHRequestsByMemberAndPeriodParams{
		MemberID:    memberID,
		Julianday:   start,
		Julianday_2: end,
	})
	if err != nil {
		return nil, err
	}
	result := make([]WFHRequest, len(rows))
	for i := range rows {
		result[i] = wfhFromSQLC(rows[i])
	}
	return result, nil
}

// GetWFHRequestsVoluntaryInPeriod is the voluntary-only sibling of
// GetWFHRequestsUsedInPeriod — it returns pending + approved WFH
// rows for a member within a period, but EXCLUDES rows with
// origin='assigned'. An Assigned WFH must not burn the member's
// voluntary quota, matching the user-facing promise in
// docs/ASSIGNED_WFH.md ("Your quota does not count Assigned
// WFHs"). The seat-cap picker (step 6 of
// plans/assigned-wfh-plan.md) also uses this so a member
// carrying many Assigned WFHs is still a fair candidate for
// further assignment based on their voluntary usage.
//
// The original GetWFHRequestsUsedInPeriod is kept unchanged
// because the on-site-floor math in the existing settlement path
// counts an Assigned WFH day toward the floor — which is correct:
// an Assigned member is WFH, not on-site. Migration 000024 + the
// upcoming picker (step 6) preserve that distinction; this
// sibling query is the quota/picker math that excludes assigned.
func (db *DB) GetWFHRequestsVoluntaryInPeriod(ctx context.Context, memberID, periodStart, periodEnd string) ([]WFHRequest, error) {
	start, err := time.Parse("2006-01-02", periodStart)
	if err != nil {
		return nil, ErrWFHInvalidDate
	}
	end, err := time.Parse("2006-01-02", periodEnd)
	if err != nil {
		return nil, ErrWFHInvalidDate
	}
	rows, err := db.queries.GetWFHRequestsVoluntaryInPeriod(ctx, sqlc.GetWFHRequestsVoluntaryInPeriodParams{
		MemberID:    memberID,
		Julianday:   start,
		Julianday_2: end,
	})
	if err != nil {
		return nil, err
	}
	result := make([]WFHRequest, len(rows))
	for i := range rows {
		result[i] = wfhFromSQLC(rows[i])
	}
	return result, nil
}

// CountVoluntaryWFHDaysByMemberInPeriod returns how many voluntary WFH
// days each member has used in the period, keyed by member id.
//
// One query for the whole team: the settlement's priority sort needs
// this count for every pending request, and asking per member was one
// query per request.
func (db *DB) CountVoluntaryWFHDaysByMemberInPeriod(ctx context.Context, periodStart, periodEnd string) (map[string]int, error) {
	start, err := time.Parse("2006-01-02", periodStart)
	if err != nil {
		return nil, ErrWFHInvalidDate
	}
	end, err := time.Parse("2006-01-02", periodEnd)
	if err != nil {
		return nil, ErrWFHInvalidDate
	}
	rows, err := db.queries.CountVoluntaryWFHDaysByMemberInPeriod(ctx, sqlc.CountVoluntaryWFHDaysByMemberInPeriodParams{
		Julianday:   start,
		Julianday_2: end,
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string]int, len(rows))
	for _, row := range rows {
		out[row.MemberID] = int(row.UsedDays)
	}
	return out, nil
}

// HasWFHRequestOnDate reports whether any wfh_requests row exists for the
// (memberID, date) pair in any status. Used by the recurring materializer
// to preserve explicit user state (withdrawn, cancelled, etc.) when filling
// gaps in the upcoming schedule.
func (db *DB) HasWFHRequestOnDate(ctx context.Context, memberID, date string) (bool, error) {
	dateTime, err := time.Parse("2006-01-02", date)
	if err != nil {
		return false, ErrWFHInvalidDate
	}
	row, err := db.queries.GetWFHRequestByMemberAndDate(ctx, sqlc.GetWFHRequestByMemberAndDateParams{
		MemberID:  memberID,
		Julianday: dateTime,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return row.ID != "", nil
}

// GetPendingForSettlement returns pending WFH requests with dates on or before the cutoff.
func (db *DB) GetPendingForSettlement(ctx context.Context, cutoffDate string) ([]WFHRequest, error) {
	cutoff, err := time.Parse("2006-01-02", cutoffDate)
	if err != nil {
		return nil, ErrWFHInvalidDate
	}
	rows, err := db.queries.GetPendingWFHRequestsForSettlement(ctx, cutoff)
	if err != nil {
		return nil, err
	}
	result := make([]WFHRequest, len(rows))
	for i := range rows {
		result[i] = wfhFromSQLC(rows[i])
	}
	return result, nil
}

// HasAnyWFHRequest reports whether any WFH request exists at all.
//
// The dashboard's "has the team got going yet" check needs to know
// whether there is one: loading every request to find out was a full
// scan of a table that grows with the team.
func (db *DB) HasAnyWFHRequest(ctx context.Context) (bool, error) {
	found, err := db.queries.HasAnyWFHRequest(ctx)
	if err != nil {
		return false, err
	}
	return found != 0, nil
}

// GetAllWFHRequests returns all WFH requests ordered by date descending.
func (db *DB) GetAllWFHRequests(ctx context.Context) ([]WFHRequest, error) {
	rows, err := db.queries.GetAllWFHRequests(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]WFHRequest, len(rows))
	for i := range rows {
		result[i] = wfhFromSQLC(rows[i])
	}
	return result, nil
}

// UpdateWFHRequestStatus updates the status and settled_at timestamp of a WFH request.
func (db *DB) UpdateWFHRequestStatus(ctx context.Context, id, status string) error {
	now := sql.NullTime{Time: time.Now().UTC(), Valid: true}
	_, err := db.queries.UpdateWFHRequestStatus(ctx, sqlc.UpdateWFHRequestStatusParams{
		Status:    status,
		SettledAt: now,
		ID:        id,
	})
	return err
}

// DenyWFHRequest flips a pending request to denied and
// records the human-readable reason in wfh_requests.denial_reason.
// Called by the settlement path; the reason rides the row to the
// dashboard, the WFH list page, the admin manage page, and the
// email notification so the user is never left guessing why a
// request was rejected (no more silent denials).
func (db *DB) DenyWFHRequest(ctx context.Context, id, reason string) error {
	now := sql.NullTime{Time: time.Now().UTC(), Valid: true}
	_, err := db.queries.DenyWFHRequest(ctx, sqlc.DenyWFHRequestParams{
		SettledAt:    now,
		DenialReason: sql.NullString{String: reason, Valid: reason != ""},
		ID:           id,
	})
	return err
}

// CancelWFHRequest cancels a pending WFH request. Only the owning member may cancel.
func (db *DB) CancelWFHRequest(ctx context.Context, id, memberID string) error {
	req, err := db.GetWFHRequestByID(ctx, id)
	if err != nil {
		return err
	}
	if req.MemberID != memberID {
		return ErrWFHNotOwner
	}
	if req.Status != WFHStatusPending {
		return ErrWFHAlreadySettled
	}
	return db.UpdateWFHRequestStatus(ctx, id, WFHStatusCancelled)
}

// WithdrawWFHRequest withdraws an approved WFH request (admin
// action) as long as the WFH date has not yet passed. The same
// rule applies to self-withdraw — the date-not-passed check is
// the only gate.
func (db *DB) WithdrawWFHRequest(ctx context.Context, id, adminUserID string) error {
	return db.withdrawWFH(ctx, id, "", adminUserID)
}

// ReassignAssignedWFH is the admin reassign path's
// bypass for the withdraw gate. It withdraws an
// origin='assigned' row directly, bypassing the
// origin check in withdrawWFH. Used by Service.AdminReassignWFH
// (Phase 3 / step 16 of plans/assigned-whf-plan.md), which
// inserts a replacement row in the same transaction so the cap
// is still met.
//
// The "reassign:" prefix on the actorUserID lets the audit
// trail distinguish admin reassigns from picker-assigned
// withdrawals (which use the actor's plain user ID via
// WithdrawWFHRequest). The query layer doesn't care — it's
// just a stored string.
// ReassignAssignedWFH withdraws the assigned row and inserts the
// replacement in one transaction.
//
// The two writes are one decision: the cap must not be short for a
// tick, and the admin must not be told the reassign failed when it
// half-succeeded. The sibling path — AcceptWFHAssignmentSwap —
// wraps the same shape of mutation in a transaction, so the pattern
// is already in the codebase.
func (db *DB) ReassignAssignedWFH(ctx context.Context, originalRowID, replacementMemberID, actorUserID, replacementDate string, settledAt time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	q := db.GetQueries().WithTx(tx)

	if withdrawErr := db.withdrawAssignedWFHRequest(ctx, q, originalRowID, actorUserID); withdrawErr != nil {
		return withdrawErr
	}

	dateTime, err := time.Parse("2006-01-02", replacementDate)
	if err != nil {
		return ErrWFHInvalidDate
	}
	if _, err := q.CreateApprovedAssignedWFHRequest(ctx, sqlc.CreateApprovedAssignedWFHRequestParams{
		ID:        uuid.New().String(),
		MemberID:  replacementMemberID,
		Date:      dateTime,
		SettledAt: sql.NullTime{Time: settledAt, Valid: true},
	}); err != nil {
		if isUniqueConstraintError(err) {
			return ErrWFHDuplicateRequest
		}
		return err
	}

	return tx.Commit()
}

// withdrawAssignedWFHRequest is the transactional half of
// WithdrawAssignedWFHRequest: the same checks, against the
// transaction's own queries.
func (db *DB) withdrawAssignedWFHRequest(ctx context.Context, q *sqlc.Queries, id, actorUserID string) error {
	req, err := q.GetWFHRequestByID(ctx, id)
	if err != nil {
		return err
	}
	if req.Status != WFHStatusApproved {
		return ErrWFHNotApproved
	}
	// past-date guard from withdrawWFH
	wfhDate, err := time.Parse("2006-01-02", req.Date.Format("2006-01-02"))
	if err != nil {
		return errors.New("invalid stored WFH date")
	}
	nowUTC := time.Now().UTC()
	today := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	if wfhDate.UTC().Before(today) {
		return ErrWFHDatePassed
	}

	_, err = q.UpdateWFHRequestWithdrawn(ctx, sqlc.UpdateWFHRequestWithdrawnParams{
		WithdrawnBy: sql.NullString{String: actorUserID, Valid: true},
		ID:          id,
	})
	return err
}

func (db *DB) WithdrawAssignedWFHRequest(ctx context.Context, id, actorUserID string) error {
	req, err := db.GetWFHRequestByID(ctx, id)
	if err != nil {
		return err
	}
	if req.Status != WFHStatusApproved {
		return ErrWFHNotApproved
	}
	// past-date guard from withdrawWFH
	wfhDate, err := time.Parse("2006-01-02", req.Date)
	if err != nil {
		return errors.New("invalid stored WFH date")
	}
	nowUTC := time.Now().UTC()
	today := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	if wfhDate.UTC().Before(today) {
		return ErrWFHDatePassed
	}

	_, err = db.queries.UpdateWFHRequestWithdrawn(ctx, sqlc.UpdateWFHRequestWithdrawnParams{
		WithdrawnBy: sql.NullString{String: actorUserID, Valid: true},
		ID:          id,
	})
	return err
}

// MarkAdminWFH inserts an admin-asserted WFH row in one shot. The
// row is created with status='approved' and is_admin_marked=1 so
// every downstream query (quota, floor, ICS, dashboard presence)
// picks it up unchanged. The UNIQUE(member_id, date) constraint
// guarantees idempotency: a second mark for the same (member, date)
// returns the UNIQUE-constraint error which the service layer
// translates into ErrWFHDuplicateRequest. We do NOT pre-check for
// the existing row here — the INSERT-and-catch-UNIQUE pattern is
// the race-safe way to handle concurrent admin marks against the
// same member on the same day.
func (db *DB) MarkAdminWFH(ctx context.Context, id, memberID, date, adminUserID string) error {
	dateTime, err := time.Parse("2006-01-02", date)
	if err != nil {
		return ErrWFHInvalidDate
	}
	markedAt := time.Now().UTC()
	_, err = db.queries.MarkAdminWFH(ctx, sqlc.MarkAdminWFHParams{
		ID:       id,
		MemberID: memberID,
		Date:     dateTime,
		MarkedBy: sql.NullString{String: adminUserID, Valid: adminUserID != ""},
		MarkedAt: sql.NullTime{Time: markedAt, Valid: true},
	})
	if isUniqueConstraintError(err) {
		return ErrWFHDuplicateRequest
	}
	return err
}

// SetAdminWFHForDate resurrects an existing WFH row to an approved,
// admin-marked row. The admin is recording reality, so the day becomes
// WFH again whatever state the row was in — withdrawn, denied, pending
// or cancelled. is_recurring is left alone: a recurring row stays a
// recurring row. The audit fields record the admin who set it.
//
// This is the write half of the admin override; the caller decides
// which row it applies to.
func (db *DB) SetAdminWFHForDate(ctx context.Context, id, adminUserID string) error {
	now := time.Now().UTC()
	_, err := db.queries.SetAdminWFHForDate(ctx, sqlc.SetAdminWFHForDateParams{
		SettledAt: sql.NullTime{Time: now, Valid: true},
		MarkedBy:  sql.NullString{String: adminUserID, Valid: adminUserID != ""},
		MarkedAt:  sql.NullTime{Time: now, Valid: true},
		ID:        id,
	})
	return err
}

// ClearAdminWFHForDate withdraws a WFH row whatever state it is in —
// including a dead row (withdrawn, denied, pending) and a
// picker-assigned one. The ordinary withdraw refuses those; the admin
// clear overrides them, because the admin is correcting the record.
//
// The audit trail keeps who cleared the day and when.
func (db *DB) ClearAdminWFHForDate(ctx context.Context, id, adminUserID string) error {
	_, err := db.queries.ClearAdminWFHForDate(ctx, sqlc.ClearAdminWFHForDateParams{
		WithdrawnBy: sql.NullString{String: adminUserID, Valid: adminUserID != ""},
		ID:          id,
	})
	return err
}

// IsAdminMarkedWFH returns true if a row with is_admin_marked=1
// exists for the given (member_id, date). Used by the dashboard
// presence builder to pick the right chip color.
func (db *DB) IsAdminMarkedWFH(ctx context.Context, memberID, date string) (bool, error) {
	dateTime, err := time.Parse("2006-01-02", date)
	if err != nil {
		return false, ErrWFHInvalidDate
	}
	flag, err := db.queries.IsAdminMarkedWFH(ctx, sqlc.IsAdminMarkedWFHParams{
		MemberID:  memberID,
		Julianday: dateTime,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return flag == 1, nil
}

// WithdrawOwnWFHRequest withdraws an approved WFH request on behalf of the owning
// member. Enforces ownership (MemberID must match). The WFH date
// must not have passed.
func (db *DB) WithdrawOwnWFHRequest(ctx context.Context, id, memberID string) error {
	return db.withdrawWFH(ctx, id, memberID, "")
}

// withdrawWFH is the shared implementation for admin and self-withdrawal. The
// memberID, when non-empty, is enforced as the owning member. The actorUserID
// is recorded as withdrawn_by.
//
// Gate: origin IN ('assigned', 'swap'). An Assigned WFH (system-allocated by
// the seat-cap picker) and a Swap WFH (target of an accepted swap) cannot be
// withdrawn — they must be swapped to a willing on-site teammate instead. The
// withdraw button in the WFH list page is hidden when origin='assigned'; this
// gate is defense-in-depth in case a request slips through. The cap stays met
// because the swap is one-out, one-in.
//
// The admin reassign path (Phase 3 / step 16 of
// plans/assigned-wfh-plan.md) needs to withdraw an assigned row
// because it explicitly moves the WFH to another member. It uses
// WithdrawAssignedWFHRequest which bypasses this gate — the
// replacement row is inserted in the same transaction so the
// cap is still met.
func (db *DB) withdrawWFH(ctx context.Context, id, memberID, actorUserID string) error {
	req, err := db.GetWFHRequestByID(ctx, id)
	if err != nil {
		return err
	}
	if req.Status != WFHStatusApproved {
		return ErrWFHNotApproved
	}
	if req.Origin == "assigned" || req.Origin == "swap" {
		return ErrWFHAssigned
	}
	if memberID != "" && req.MemberID != memberID {
		return ErrWFHNotOwner
	}

	// Withdrawable as long as the WFH date has not yet passed.
	// "today" is still withdrawable; "yesterday" is not.
	wfhDate, err := time.Parse("2006-01-02", req.Date)
	if err != nil {
		return errors.New("invalid stored WFH date")
	}
	nowUTC := time.Now().UTC()
	today := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	if wfhDate.UTC().Before(today) {
		return ErrWFHDatePassed
	}

	_, err = db.queries.UpdateWFHRequestWithdrawn(ctx, sqlc.UpdateWFHRequestWithdrawnParams{
		WithdrawnBy: sql.NullString{String: actorUserID, Valid: actorUserID != ""},
		ID:          id,
	})
	return err
}
