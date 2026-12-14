package wfh

import (
	"context"

	"github.com/inful/madhatter/internal/database"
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
// System-assigned and swap rows are never withdrawn here: they move
// through the reassign path, which keeps the seat cap intact.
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

		own, err := s.withdrawLeaveesOwnWFH(ctx, leave.MemberID, dateStr, actorUserID, actorName)
		if err != nil {
			return withdrawn, err
		}
		withdrawn = append(withdrawn, own...)

		others, err := s.withdrawWFHUntilFloorHolds(ctx, dateStr, actorUserID, actorName)
		if err != nil {
			return withdrawn, err
		}
		withdrawn = append(withdrawn, others...)
	}

	return withdrawn, nil
}

// withdrawLeaveesOwnWFH withdraws the member's own approved WFH on
// the given date.
func (s *Service) withdrawLeaveesOwnWFH(ctx context.Context, memberID, date, actorUserID, actorName string) ([]database.WFHRequest, error) {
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
		withdrawn, err := s.withdrawApprovedWFH(ctx, *row, actorUserID, actorName, leaveConflictReason)
		if err != nil {
			return nil, err
		}
		return []database.WFHRequest{withdrawn}, nil
	}
	return nil, nil
}

// withdrawWFHUntilFloorHolds withdraws other members' approved WFH on
// the date until the on-site floor holds.
func (s *Service) withdrawWFHUntilFloorHolds(ctx context.Context, date, actorUserID, actorName string) ([]database.WFHRequest, error) {
	withdrawn := []database.WFHRequest{}

	for {
		excess, err := s.slotsOverFloor(ctx, date)
		if err != nil {
			return withdrawn, err
		}
		if excess <= 0 {
			return withdrawn, nil
		}

		rows, err := s.db.GetApprovedWFHRequestsByDateOrderedBySettled(ctx, date)
		if err != nil {
			return withdrawn, err
		}
		row, ok := pickWithdrawableWFH(rows)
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
	}
}

// slotsOverFloor is how many people too many are away on the date.
// A positive number means the day is over capacity.
func (s *Service) slotsOverFloor(ctx context.Context, date string) (int, error) {
	cohort, err := s.NewCohort(ctx, date)
	if err != nil {
		return 0, err
	}
	capacity := len(cohort.All) - s.MinOnsiteCount(len(cohort.All))
	return cohort.SlotsUsed() - capacity, nil
}

// pickWithdrawableWFH returns the most recently settled approved WFH
// row that may be withdrawn.
func pickWithdrawableWFH(rows []database.WFHRequest) (database.WFHRequest, bool) {
	for i := range rows {
		if !withdrawableWFHOrigin(rows[i].Origin) {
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

// leaveConflictReason is the reason the affected member is given when
// their WFH day is withdrawn to keep the team above the on-site floor.
const leaveConflictReason = "An approved leave left too few people on site, so this WFH day was withdrawn. Please pick another day."
