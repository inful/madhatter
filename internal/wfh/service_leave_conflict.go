package wfh

import (
	"context"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/dates"
)

// WithdrawWFHConflictingWithLeave withdraws the WFH days that clash
// with an approved leave, so approving leave never leaves the team
// below the on-site floor.
//
// For every day of the leave:
//
//  1. the leavee's own approved WFH on that day is withdrawn — they
//     are on leave, so they cannot be working from home;
//  2. if the day is still over capacity (more people away than the
//     floor allows), other members' approved WFH is withdrawn, most
//     recently settled first, until the floor holds.
//
// Days that have already passed are left alone — a WFH day cannot be
// withdrawn once it is behind us.
//
// The leave must already be committed: the headcount is read from the
// database, so the leavee's absence is only visible once its row
// exists.
//
// System-assigned and swap rows are never withdrawn here: they move
// through the reassign path, which keeps the seat cap intact.
//
// The WFH of a member who never comes on site is never withdrawn,
// either. They are not in the office to begin with, so their WFH day
// frees no seat — withdrawing it would change their working pattern
// for nothing. When that leaves the day short, it stays short, which
// is what the approval guidance showed the admin.
//
// The affected members are notified. The withdrawn rows are returned
// so the caller can report them.
func (s *Service) WithdrawWFHConflictingWithLeave(ctx context.Context, leave database.LeaveRecord, actorUserID, actorName string) ([]database.WFHRequest, error) {
	withdrawn := []database.WFHRequest{}

	for d := leave.StartDate; !d.After(leave.EndDate); d = d.AddDate(0, 0, 1) {
		if !s.CanWithdraw(d) {
			continue
		}
		dateStr := d.Format("2006-01-02")
		// Weekends and public holidays carry no on-site headcount —
		// the approval guidance skips them, so this must too.
		if dates.IsWeekend(d) || s.IsHoliday(dateStr) {
			continue
		}

		// One snapshot of the day for both steps: who is away, who
		// never comes on site, and who is in the office.
		cohort, err := s.NewCohort(ctx, dateStr)
		if err != nil {
			return withdrawn, err
		}

		own, err := s.withdrawLeaveesOwnWFH(ctx, leave.MemberID, dateStr, cohort, actorUserID, actorName)
		if err != nil {
			return withdrawn, err
		}
		withdrawn = append(withdrawn, own...)

		others, err := s.withdrawWFHUntilFloorHolds(ctx, dateStr, cohort, actorUserID, actorName)
		if err != nil {
			return withdrawn, err
		}
		withdrawn = append(withdrawn, others...)
	}

	return withdrawn, nil
}

// withdrawLeaveesOwnWFH withdraws the member's own approved WFH on
// the given date.
//
// A seat-cap-assigned or swapped row is deliberately left alone: those
// rows are moved through the reassign flow, which keeps the seat cap
// intact. The leavee's own voluntary WFH — the common case — is
// withdrawn, which frees their quota slot too.
//
// A member who never comes on site keeps their WFH day: they are on
// leave, so the day does not change for them, and their working
// pattern is not ours to change.
func (s *Service) withdrawLeaveesOwnWFH(ctx context.Context, memberID, date string, cohort *Cohort, actorUserID, actorName string) ([]database.WFHRequest, error) {
	if _, permanent := cohort.PermanentWFH[memberID]; permanent {
		return nil, nil
	}

	rows, err := s.db.GetApprovedWFHRequestsByDateOrderedBySettled(ctx, date)
	if err != nil {
		return nil, err
	}

	for i := range rows {
		row := &rows[i]
		if row.MemberID != memberID {
			continue
		}
		if !withdrawableWFHOrigin(row.Origin) {
			continue
		}
		withdrawn, err := s.withdrawApprovedWFH(ctx, *row, actorUserID, actorName, leavesOwnWFHReason)
		if err != nil {
			return nil, err
		}
		return []database.WFHRequest{withdrawn}, nil
	}
	return nil, nil
}

// withdrawWFHUntilFloorHolds withdraws other members' approved WFH on
// the date until the on-site floor holds.
//
// The count is the physical one: how many people are actually in the
// office that day. It is the same count the approval guidance shows
// the admin, so a "below floor" verdict means the system really does
// try to fix it.
func (s *Service) withdrawWFHUntilFloorHolds(ctx context.Context, date string, cohort *Cohort, actorUserID, actorName string) ([]database.WFHRequest, error) {
	withdrawn := []database.WFHRequest{}

	for {
		shortfall := s.MinOnsiteCount(cohort.PoolSize()) - len(cohort.OnSite())
		if shortfall <= 0 {
			return withdrawn, nil
		}

		rows, err := s.db.GetApprovedWFHRequestsByDateOrderedBySettled(ctx, date)
		if err != nil {
			return withdrawn, err
		}
		row, ok := pickWithdrawableWFH(rows, cohort)
		if !ok {
			// Nothing left to free — the day stays short, which is
			// what the approval guidance showed the admin.
			return withdrawn, nil
		}

		freed, err := s.withdrawApprovedWFH(ctx, row, actorUserID, actorName, leaveConflictReason)
		if err != nil {
			return withdrawn, err
		}
		withdrawn = append(withdrawn, freed)

		// The withdrawal puts one more person in the office: the
		// headcount has to be read again.
		cohort, err = s.NewCohort(ctx, date)
		if err != nil {
			return withdrawn, err
		}
	}
}

// pickWithdrawableWFH returns the most recently settled approved WFH
// row that may be withdrawn.
//
// The WFH of a member who is already away that day is skipped:
// freeing it would not bring anybody into the office.
//
// The WFH of a member who never comes on site is skipped for the same
// reason — they are not in the office to begin with, so there is no
// seat to free. Their working pattern is not ours to change either.
func pickWithdrawableWFH(rows []database.WFHRequest, cohort *Cohort) (database.WFHRequest, bool) {
	for i := range rows {
		if !withdrawableWFHOrigin(rows[i].Origin) {
			continue
		}
		if _, isAway := cohort.OnLeave[rows[i].MemberID]; isAway {
			continue
		}
		if _, permanent := cohort.PermanentWFH[rows[i].MemberID]; permanent {
			continue
		}
		return rows[i], true
	}
	return database.WFHRequest{}, false
}

// withdrawApprovedWFH withdraws one approved row and notifies the
// member.
func (s *Service) withdrawApprovedWFH(ctx context.Context, row database.WFHRequest, actorUserID, actorName, reason string) (database.WFHRequest, error) {
	if err := s.db.WithdrawWFHRequest(ctx, row.ID, actorUserID); err != nil {
		return database.WFHRequest{}, err
	}

	withdrawn, err := s.db.GetWFHRequestByID(ctx, row.ID)
	if err != nil {
		return database.WFHRequest{}, err
	}

	s.fireWFHStateChangedWithReason(ctx, *withdrawn, database.WFHStatusApproved, database.WFHStatusWithdrawn, reason, actorName)
	return *withdrawn, nil
}

// withdrawableWFHOrigin reports whether a row may be withdrawn by an
// admin. System-assigned and swap rows move through the reassign path
// instead, so they are left alone.
func withdrawableWFHOrigin(origin string) bool {
	return origin != "assigned" && origin != "swap"
}

// The reasons the affected member is given when their WFH day is
// withdrawn.
//
// The leavee's own day was not freed to make room for somebody else:
// they are away that day, so their WFH day cannot stand. The other
// members give up a day to keep the team above the on-site floor.
const (
	leavesOwnWFHReason = "You are on leave that day, so your WFH day was withdrawn and your quota slot was freed."

	leaveConflictReason = "An approved leave left too few people on site, so this WFH day was withdrawn. Please pick another day."

	// leaveConflictDenialReason is the reason a pending request is
	// denied at settlement because the member is away that day. The
	// request never becomes a WFH day, so the quota day is not spent.
	leaveConflictDenialReason = "You are on leave that day, so this WFH request was denied and no quota day was spent."
)
