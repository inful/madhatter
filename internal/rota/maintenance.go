package rota

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/dates"
	"github.com/inful/madhatter/internal/notify"
)

const scheduleDaysAhead = 14

// ScheduleMaintenance handles automatic schedule maintenance and updates.
type ScheduleMaintenance struct {
	db     *database.DB
	engine *Engine
}

// NewScheduleMaintenance creates a new schedule maintenance service.
func NewScheduleMaintenance(db *database.DB) *ScheduleMaintenance {
	return &ScheduleMaintenance{
		db:     db,
		engine: NewEngine(db),
	}
}

// SetHolidayChecker configures holiday-aware skipping for maintenance operations.
func (sm *ScheduleMaintenance) SetHolidayChecker(checker HolidayChecker) {
	sm.engine.SetHolidayChecker(checker)
}

// SetNotifier wires a notifier that the engine calls after assigning
// covers. nil disables notifications; tests can omit the dependency.
//
// The engine that fires the cover event is the one inside this
// service, so the notifier has to be wired here: wiring it on some
// other engine leaves the notification silent.
func (sm *ScheduleMaintenance) SetNotifier(n notify.CoverSink) {
	sm.engine.SetNotifier(n)
}

// EnsureSchedule guarantees that a schedule exists for the next 14 days from today.
// It scans the entire 14-day window and fills any gaps, not just at the end.
// This handles cases where assignments were deleted (e.g., team member removed).
// Returns true if new assignments were created, false if schedule was already complete.
func (sm *ScheduleMaintenance) EnsureSchedule(ctx context.Context) (bool, error) {
	today := time.Now().UTC().Format("2006-01-02")
	todayTime, err := time.Parse("2006-01-02", today)
	if err != nil {
		return false, fmt.Errorf("failed to parse today date: %w", err)
	}
	endDate := todayTime.AddDate(0, 0, scheduleDaysAhead)

	// First reconcile stale covers in the 14-day window
	if err = sm.reconcileCoversForDateRange(ctx, todayTime, endDate); err != nil {
		return false, fmt.Errorf("failed to reconcile covers: %w", err)
	}

	// Generate assignments for the entire 14-day window, filling any gaps
	// This ensures that deleted assignments (e.g., from removed team members) are replaced
	return sm.GenerateMissingDays(ctx, todayTime, endDate)
}

// GetScheduleGap calculates the date range that needs assignments.
// Returns start and end dates for the gap, or empty strings if no gap exists.
func (sm *ScheduleMaintenance) GetScheduleGap(ctx context.Context) (string, string, error) {
	today := time.Now().UTC().Format("2006-01-02")
	todayTime, err := time.Parse("2006-01-02", today)
	if err != nil {
		return "", "", fmt.Errorf("failed to parse today date: %w", err)
	}

	latestAssignmentDate, err := sm.db.GetLatestAssignmentDate(ctx)
	if err != nil {
		return "", "", fmt.Errorf("failed to get latest assignment date: %w", err)
	}

	startDate := todayTime
	if latestAssignmentDate != "" {
		startDate, err = time.Parse("2006-01-02", latestAssignmentDate)
		if err != nil {
			return "", "", fmt.Errorf("failed to parse latest assignment date %s: %w", latestAssignmentDate, err)
		}
		startDate = startDate.AddDate(0, 0, 1)
	}

	endDate := todayTime.AddDate(0, 0, scheduleDaysAhead)

	if startDate.After(endDate) {
		return "", "", nil
	}

	hasBusinessDays, err := sm.hasBusinessGap(ctx, startDate, endDate)
	if err != nil {
		return "", "", err
	}
	if !hasBusinessDays {
		return "", "", nil
	}

	return startDate.Format("2006-01-02"), endDate.Format("2006-01-02"), nil
}

func (sm *ScheduleMaintenance) hasBusinessGap(ctx context.Context, startDate, endDate time.Time) (bool, error) {
	for currentDate := startDate; !currentDate.After(endDate); currentDate = currentDate.AddDate(0, 0, 1) {
		if dates.IsWeekend(currentDate) {
			continue
		}

		dateStr := currentDate.Format("2006-01-02")
		assignments, err := sm.db.GetAssignmentsByDate(ctx, dateStr)
		if err != nil {
			return false, fmt.Errorf("failed to check assignments for %s: %w", dateStr, err)
		}

		if len(assignments) == 0 {
			return true, nil
		}
	}

	return false, nil
}

// GenerateMissingDays generates assignments for a date range.
// This is the core method that implements "static as possible" scheduling.
// It only creates assignments for dates that don't have any assignments yet.
// Returns true if assignments were created, false otherwise.
//
// The R1 (original-HAT) rotation index is read from the persisted
// R1 state on every date, so there is no in-memory cursor to seed
// or carry across calls. The state advances on every original
// assignment write, regardless of how this method is called (full
// schedule, gap fill, regeneration).
func (sm *ScheduleMaintenance) GenerateMissingDays(ctx context.Context, startDate, endDate time.Time) (bool, error) {
	// Get existing assignments and validate
	datesWithAssignments, err := sm.getDatesWithAssignments(ctx, startDate, endDate)
	if err != nil {
		return false, err
	}

	// Get active team members
	members, err := sm.db.GetActiveTeamMembers(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to get active team members: %w", err)
	}

	if len(members) == 0 {
		return false, errors.New("no active team members")
	}

	// Generate assignments for missing dates
	return sm.generateAssignmentsForMissingDates(ctx, startDate, endDate, datesWithAssignments, members)
}

// getDatesWithAssignments retrieves all dates that already have assignments in the given range.
func (sm *ScheduleMaintenance) getDatesWithAssignments(ctx context.Context, startDate, endDate time.Time) (map[string]bool, error) {
	existingAssignments, err := sm.db.GetAssignmentsByDateRange(
		ctx,
		startDate.Format("2006-01-02"),
		endDate.Format("2006-01-02"),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to get existing assignments: %w", err)
	}

	datesWithAssignments := make(map[string]bool)
	for _, assignment := range existingAssignments {
		datesWithAssignments[assignment.Date] = true
	}

	return datesWithAssignments, nil
}

// getStartingMemberIndex was removed when the R1 (original-HAT)
// rotation became a persisted state. The previous implementation
// walked back up to 30 days looking for the most recent
// non-cover original assignment so a sub-range regeneration could
// pick up where the prior range left off. That work is now
// unnecessary: the R1 state row holds (last_date, last_index) and
// r1RotationIndex advances from it directly, so every call to
// processDate continues the rotation from wherever the last
// successful write landed.

// generateAssignmentsForMissingDates creates assignments only for dates without them.
func (sm *ScheduleMaintenance) generateAssignmentsForMissingDates(
	ctx context.Context,
	startDate, endDate time.Time,
	datesWithAssignments map[string]bool,
	members []database.TeamMember,
) (bool, error) {
	createdAny := false
	currentDate := startDate

	for currentDate.Before(endDate.AddDate(0, 0, 1)) {
		if sm.shouldSkipDate(currentDate, datesWithAssignments) {
			currentDate = currentDate.AddDate(0, 0, 1)
			continue
		}

		if err := sm.engine.processDate(ctx, currentDate, members); err != nil {
			return createdAny, fmt.Errorf("failed to create assignment for %s: %w",
				currentDate.Format("2006-01-02"), err)
		}

		createdAny = true
		currentDate = currentDate.AddDate(0, 0, 1)
	}

	return createdAny, nil
}

// shouldSkipDate determines if a date should be skipped for assignment.
func (sm *ScheduleMaintenance) shouldSkipDate(date time.Time, datesWithAssignments map[string]bool) bool {
	dateStr := date.Format("2006-01-02")

	// Skip if this date already has assignments.
	if datesWithAssignments[dateStr] {
		return true
	}

	// Skip weekends.
	if dates.IsWeekend(date) {
		return true
	}

	// Skip holidays so that processDate is never called on them and createdAny
	// is only set when an assignment is actually written.
	if sm.engine.holidayChecker != nil && sm.engine.holidayChecker(date) {
		return true
	}

	return false
}

// HandleTeamChange processes team member changes and updates the schedule accordingly.
// When a member is added or removed, the rotation may need adjustment.
func (sm *ScheduleMaintenance) HandleTeamChange(ctx context.Context) error {
	// Simply ensure the schedule is complete
	// The rotation will naturally adjust based on current team members
	_, err := sm.EnsureSchedule(ctx)
	return err
}

// RegenerateSchedule creates a fresh schedule from scratch, replacing all existing assignments
// in the specified date range. This is useful for initial team setup or schedule resets.
//
// The R1 rotation index is read from the persisted R1 state on every
// date, so regeneration continues the rotation from wherever the
// last successful write landed. The state advances as each new
// original assignment is written, so a re-run of this method (after
// a DeleteAssignmentsInRange) produces a self-consistent schedule
// without any look-back logic.
func (sm *ScheduleMaintenance) RegenerateSchedule(ctx context.Context, start, end time.Time) (int, error) {
	// Get active team members before rebuilding the range.
	members, err := sm.db.GetActiveTeamMembers(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get active team members: %w", err)
	}

	if len(members) == 0 {
		return 0, errors.New("no active team members")
	}

	assignments, err := sm.db.GetAssignmentsByDateRange(
		ctx,
		start.Format("2006-01-02"),
		end.Format("2006-01-02"),
	)
	if err != nil {
		return 0, fmt.Errorf("failed to get assignments: %w", err)
	}

	// The days an accepted swap owns are left alone. The swap row
	// points at the assignment rows and the assignment rows go with
	// the swap (ON DELETE CASCADE): deleting them took the accepted
	// swap with them, and processDate recreated each day with its
	// pre-swap owner.
	swappedDays := swappedDates(assignments)

	if err = sm.regenerateInTransaction(ctx, start, end, members, assignments, swappedDays); err != nil {
		return 0, err
	}

	// Count how many assignments were created
	assignments, err = sm.db.GetAssignmentsByDateRange(
		ctx,
		start.Format("2006-01-02"),
		end.Format("2006-01-02"),
	)
	if err != nil {
		return 0, err
	}

	return len(assignments), nil
}

// swappedDates returns the dates that hold a swapped assignment row.
// Those days belong to the swap.
func swappedDates(assignments []database.RotaAssignment) map[string]bool {
	days := make(map[string]bool)
	for i := range assignments {
		if assignments[i].IsSwapped {
			days[assignments[i].Date] = true
		}
	}
	return days
}

// regenerateInTransaction deletes the range's assignments and rebuilds
// it, in one transaction.
//
// The two halves used to be separate statements, each its own write.
// A failure in the middle — the request dies at the server's write
// timeout, the database is busy, a member is deleted while the pass
// runs — left the range half rebuilt: the days before the failure
// carried new rows and the days after it carried nothing at all, so
// nobody was on duty for them.
//
// The transaction carries the rotation state with it, so a rolled
// back regeneration leaves the rotation where it was too.
func (sm *ScheduleMaintenance) regenerateInTransaction(
	ctx context.Context,
	start, end time.Time,
	members []database.TeamMember,
	assignments []database.RotaAssignment,
	swappedDays map[string]bool,
) error {
	tx, err := sm.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to start the regeneration transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	// The engine that writes inside the transaction.
	txEngine := sm.engine.withDB(sm.db.WithTx(tx))

	// Delete the assignments the swaps do not own.
	if err := txEngine.deleteRegenerableAssignments(ctx, assignments, swappedDays); err != nil {
		return err
	}

	for currentDate := start; !currentDate.After(end); currentDate = currentDate.AddDate(0, 0, 1) {
		if swappedDays[currentDate.Format("2006-01-02")] {
			continue
		}
		if err := txEngine.processDate(ctx, currentDate, members); err != nil {
			return fmt.Errorf("failed to regenerate assignment for %s: %w",
				currentDate.Format("2006-01-02"), err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit the regenerated schedule: %w", err)
	}
	committed = true
	return nil
}

// deleteRegenerableAssignments removes the assignments a regeneration
// replaces: the rows no swap owns, on the days no swap owns. The
// swapped rows and the days around them stay exactly as the swap
// left them.
//
// It lives on the Engine so the regeneration can run it inside its
// transaction, on the engine that writes there.
func (e *Engine) deleteRegenerableAssignments(ctx context.Context, assignments []database.RotaAssignment, swappedDays map[string]bool) error {
	for i := range assignments {
		assignment := assignments[i]
		if assignment.IsSwapped || swappedDays[assignment.Date] {
			continue
		}
		if err := e.db.DeleteRotaAssignment(ctx, assignment.ID); err != nil {
			return fmt.Errorf("failed to delete assignment %s: %w", assignment.ID, err)
		}
	}
	return nil
}

// scheduleWindowEnd returns the last day the rota's rolling window
// reaches: today plus scheduleDaysAhead.
//
// The leave path may only fill inside that window. Filling beyond it
// writes a row with a gap between it and the last filled day, and the
// R1 rotation anchor moves to that row: every day generated after
// that is then derived by walking backwards from the far-future
// anchor, so the member order stops being a continuation of the days
// already on the board.
//
// A leave outside the window is applied when the window reaches it,
// which is what the ordinary fill does. The end state is the same —
// the day is staffed, and the leaver gets a cover when the rotation
// puts them on duty that day.
func scheduleWindowEnd() time.Time {
	today := time.Now().UTC().Truncate(dates.HoursPerDay * time.Hour)
	return today.AddDate(0, 0, scheduleDaysAhead)
}

// clampFillToWindow clamps the range the leave path may fill to the
// window the rota owns. The start is left alone: the reconciler can
// empty a day in the past (the member was deleted and their row went
// with it), and that day needs filling again. The end is clamped,
// because a day beyond the window is not the rota's to fill yet.
//
// A range that lies entirely outside the window comes back empty.
//
// A leave dated years ago never reaches the fill: the leave rules
// bound how far back a leave may start (the rota's own window), and
// the window is what the rota keeps.
func clampFillToWindow(start, end time.Time) (time.Time, time.Time) {
	if windowEnd := scheduleWindowEnd(); end.After(windowEnd) {
		end = windowEnd
	}
	return start, end
}

// HandleLeaveChange processes leave changes and updates cover assignments.
// This reconciles covers for the specific leave and assigns new ones as needed.
func (sm *ScheduleMaintenance) HandleLeaveChange(ctx context.Context, leaveID string) error {
	// Get the leave to know which dates to reconcile
	leave, err := sm.db.GetLeaveByID(ctx, leaveID)
	if err != nil {
		return err
	}

	// Reconcile covers for this specific leave's date range
	if err := sm.reconcileCoversForDateRange(ctx, leave.StartDate, leave.EndDate); err != nil {
		return err
	}

	// Refill any day the reconciler left empty. A cover whose
	// original assignment is gone is stale and goes, and a day with
	// no rows left is a day nobody is on duty for. The cover pass
	// cannot fill it: the engine looks for the leaver's own
	// assignment and finds none.
	//
	// The refill stops at the rota's window: a day beyond it is not
	// the rota's to fill yet, and filling it would move the R1
	// rotation anchor past the days in between.
	fillStart, fillEnd := clampFillToWindow(leave.StartDate, leave.EndDate)
	if _, err := sm.GenerateMissingDays(ctx, fillStart, fillEnd); err != nil {
		return fmt.Errorf("failed to refill the leave window: %w", err)
	}

	// Then assign the covers for the whole active leave set, walked
	// in a defined order. Assigning only this leave would make the
	// split of the cover work depend on the order the leave requests
	// arrived in: the rotation is a sequence, and each leave reads
	// whatever the previous one left behind.
	return sm.engine.AssignCoversForActiveLeaves(ctx)
}

// HandleLeaveEdit reconciles the covers after a leave's dates moved.
// The member is no longer away on the days the leave used to cover,
// so the covers on those days are stale and must go — otherwise the
// rota shows somebody covering a colleague who is at their desk. The
// new days need covers, so the span of both windows is reconciled.
//
// oldStartDate and oldEndDate are the dates the leave had before the
// edit (YYYY-MM-DD).
func (sm *ScheduleMaintenance) HandleLeaveEdit(ctx context.Context, leaveID, oldStartDate, oldEndDate string) error {
	leave, err := sm.db.GetLeaveByID(ctx, leaveID)
	if err != nil {
		return err
	}

	oldStart, err := time.Parse("2006-01-02", oldStartDate)
	if err != nil {
		return fmt.Errorf("failed to parse the old leave start date %q: %w", oldStartDate, err)
	}
	oldEnd, err := time.Parse("2006-01-02", oldEndDate)
	if err != nil {
		return fmt.Errorf("failed to parse the old leave end date %q: %w", oldEndDate, err)
	}

	// The span of the old and the new window: the covers on the days
	// the leave used to cover are stale, and the covers on the new
	// days are needed.
	start, end := oldStart, oldEnd
	if leave.StartDate.Before(start) {
		start = leave.StartDate
	}
	if leave.EndDate.After(end) {
		end = leave.EndDate
	}

	if err := sm.reconcileCoversForDateRange(ctx, start, end); err != nil {
		return err
	}

	// Refill any day the stale cover left empty. The refill works on
	// the same span as the reconciler: the days the leave moved to
	// need somebody on duty too. It stops at the rota's window, for
	// the same reason as in HandleLeaveChange.
	fillStart, fillEnd := clampFillToWindow(start, end)
	if _, err := sm.GenerateMissingDays(ctx, fillStart, fillEnd); err != nil {
		return fmt.Errorf("failed to refill the leave window: %w", err)
	}

	// Then assign the covers for the whole active leave set, walked
	// in a defined order (see HandleLeaveChange).
	return sm.engine.AssignCoversForActiveLeaves(ctx)
}

// HandleLeaveDelete deletes a leave record and restores the original schedule for
// the affected date range. It must be called instead of deleting the record directly
// so that orphaned cover/placeholder rows are cleaned up before GenerateMissingDays
// refills those slots with the correct round-robin assignments.
func (sm *ScheduleMaintenance) HandleLeaveDelete(ctx context.Context, leaveID string) error {
	// Read dates before deletion so we know which range to reconcile afterwards.
	leave, err := sm.db.GetLeaveByID(ctx, leaveID)
	if err != nil {
		return fmt.Errorf("failed to get leave record: %w", err)
	}

	startDate := leave.StartDate
	endDate := leave.EndDate

	if err := sm.db.DeleteLeaveRecord(ctx, leaveID); err != nil {
		return fmt.Errorf("failed to delete leave record: %w", err)
	}

	// Remove stale covers (and their paired placeholder rows) for the leave window.
	if err := sm.reconcileCoversForDateRange(ctx, startDate, endDate); err != nil {
		return fmt.Errorf("failed to reconcile covers after leave deletion: %w", err)
	}

	// Refill any now-empty slots in the leave window with the correct assignments.
	// It stops at the rota's window, for the same reason as in HandleLeaveChange.
	fillStart, fillEnd := clampFillToWindow(startDate, endDate)
	if _, err := sm.GenerateMissingDays(ctx, fillStart, fillEnd); err != nil {
		return fmt.Errorf("failed to regenerate assignments after leave deletion: %w", err)
	}

	return nil
}

// reconcileCoversForDateRange removes stale covers for a specific date range.
func (sm *ScheduleMaintenance) reconcileCoversForDateRange(ctx context.Context, startDate, endDate time.Time) error {
	leaveIndex, err := sm.buildLeaveIndex(ctx, startDate, endDate)
	if err != nil {
		return err
	}

	// Get all assignments in the specified range
	assignments, err := sm.db.GetAssignmentsByDateRange(
		ctx,
		startDate.Format("2006-01-02"),
		endDate.Format("2006-01-02"),
	)
	if err != nil {
		return fmt.Errorf("failed to get assignments for reconciliation: %w", err)
	}

	// Check each cover assignment
	for i := range assignments {
		assignment := &assignments[i]
		if !assignment.IsCover {
			continue
		}
		// A swap set this row — the swap owns it, not the cover
		// scheduler. The engine's cover writer leaves these rows
		// strictly alone, and so does the reconciler: deleting one
		// would silently undo an accepted swap while the hat_swaps
		// row still says "accepted".
		if assignment.IsSwapped {
			continue
		}
		if !coverIsStale(assignment, assignments, leaveIndex) {
			continue
		}
		if err := sm.db.DeleteRotaAssignment(ctx, assignment.ID); err != nil {
			return fmt.Errorf("failed to remove stale cover %s: %w", assignment.ID, err)
		}
	}

	return nil
}

// coverIsStale reports whether a cover row should go.
//
// A cover whose original assignment is gone — the member was deleted,
// and the original row went with it (ON DELETE SET NULL) — can no
// longer be matched to a leave. Nobody can tell it is stale, and the
// gap filler sees the day as staffed, so it would never be filled.
//
// A cover whose original member was never away that day is stale: no
// absence asked for it. A cover that served an absence which has
// since ended is not stale — the index holds the finished absences
// too, and the cover is the record of who covered for whom.
func coverIsStale(assignment *database.RotaAssignment, assignments []database.RotaAssignment, leaveIndex map[string]map[string]bool) bool {
	if assignment.OriginalAssignmentID == nil {
		return true
	}

	originalMemberID := findOriginalMemberID(assignments, assignment.OriginalAssignmentID)
	if originalMemberID == "" {
		return false
	}

	membersOnDate := leaveIndex[assignment.Date]
	onLeave := membersOnDate != nil && membersOnDate[originalMemberID]
	return !onLeave
}

func (sm *ScheduleMaintenance) buildLeaveIndex(ctx context.Context, startDate, endDate time.Time) (map[string]map[string]bool, error) {
	leaveIndex := make(map[string]map[string]bool)

	// One query for the whole window: the dashboard asks for this on
	// every page view, and a query per day made it cost fourteen
	// round-trips against the single SQLite writer.
	//
	// The finished absences are in the index too. A leave that has
	// ended is still an absence, and the cover that served it is the
	// history the rota keeps. An index without them judged that
	// cover stale — "the original member is no longer away that day"
	// — and deleted it on every server start, so the rota said the
	// absent member was on duty on a day somebody else covered.
	leaves, err := sm.db.GetQueries().GetLeaveRecordsInRangeIncludingCompleted(ctx,
		sqlc.GetLeaveRecordsInRangeIncludingCompletedParams{
			StartDate: startDate,
			EndDate:   endDate,
		})
	if err != nil {
		return nil, fmt.Errorf("failed to load leaves for %s..%s: %w",
			startDate.Format("2006-01-02"), endDate.Format("2006-01-02"), err)
	}

	for i := range leaves {
		leave := &leaves[i]
		// A leave covers every day from its start to its end, so it
		// is indexed on each of them — the reconciler asks whether
		// the member was away on the day of a cover.
		for day := leave.StartDate; !day.After(leave.EndDate); day = day.AddDate(0, 0, 1) {
			dateStr := day.Format("2006-01-02")
			membersOnDate, ok := leaveIndex[dateStr]
			if !ok {
				membersOnDate = make(map[string]bool, len(leaves))
				leaveIndex[dateStr] = membersOnDate
			}
			membersOnDate[leave.MemberID] = true
		}
	}

	return leaveIndex, nil
}

// findOriginalMemberID finds the member ID of the original assignment.
func findOriginalMemberID(assignments []database.RotaAssignment, originalAssignmentID *string) string {
	if originalAssignmentID == nil {
		return ""
	}
	for i := range assignments {
		if assignments[i].ID == *originalAssignmentID {
			return assignments[i].MemberID
		}
	}
	return ""
}

// findMemberIndex was removed when the R1 (original-HAT) rotation
// became a persisted state. The previous implementation lived here
// because the look-back logic in getStartingMemberIndex needed to
// find the index of a member by ID; both that look-back and the
// helper that supported it are gone, replaced by the state-based
// r1RotationIndex.
