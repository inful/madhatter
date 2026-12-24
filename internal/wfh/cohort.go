package wfh

import (
	"context"

	"github.com/inful/madhatter/internal/database"
)

// Cohort is the per-date snapshot of who's on-site, on leave, WFH,
// exempt, or permanent WFH for a single calendar date. Build it once
// with NewCohort and reuse the same snapshot for every projection
// the caller needs: the picker candidate set, the eligible-swap-
// target set, the slots-used count for settlement, the on-site ID
// list for the co-presence writer, and the on-site headcount.
//
// Cohort follows the WFH service's view of "on leave": any leave
// row for the date counts, regardless of leave status. The
// dashboard's "confirmed leave" view (status in {pending, assigned})
// is a different contract — pinned by TestLoadChairsData_StaleLeaveIgnored
// and TestLoadChairsData_PendingWFHIgnored — and is intentionally
// not modeled here.
type Cohort struct {
	// Date is the calendar date this snapshot represents, formatted
	// as "2006-01-02".
	Date string
	// All is every active team member, in the order returned by
	// GetActiveTeamMembers. Used as the starting set for every
	// projection.
	All []database.TeamMember
	// OnLeave is the set of member IDs that have any leave row
	// overlapping this date, regardless of status. The WFH service
	// counts them all because by the time the picker / settlement
	// runs, the leave subsystem has finalized the schedule.
	OnLeave map[string]struct{}
	// PermanentWFH is the set of member IDs that never come
	// on-site. They are excluded from OnSite, Candidates, and
	// EligibleSwapTargets.
	PermanentWFH map[string]struct{}
	// ApprovedWFH is the set of member IDs with a WFH request
	// status=approved for this date. Pending / denied / withdrawn
	// rows do not count — settlement hasn't approved them yet.
	ApprovedWFH map[string]struct{}
	// RequestedOn is the set of member IDs with ANY wfh_requests
	// row for this date, whatever its status. A member with a row
	// cannot be picked by the seat-cap picker: the insert would
	// collide with the existing row, so the candidate is dropped
	// and the office would stay over cap.
	RequestedOn map[string]struct{}
	// Exempt is the set of member IDs the admin has marked
	// exempt from picker assignment. They stay in OnSite but
	// are excluded from Candidates and EligibleSwapTargets.
	Exempt map[string]struct{}
	// AtHome is the set of member IDs who are working from home on
	// this date, by the shared rule (database.AtHomeMemberIDs):
	// an approved row, or a contractual recurring weekday — unless an
	// explicit decision for the date says otherwise.
	//
	// The cohort used to count only the rows that exist, so a
	// contractual day whose recurring row the materialiser had not
	// written yet put the member in the office. The seat cap and
	// the leave-conflict floor then counted a person who was at home
	// as present, and the two surfaces disagreed about the same day.
	// Every surface that answers "who is at home on this day" goes
	// through the one rule, so they cannot disagree.
	AtHome map[string]struct{}

	// Pre-computed projections. The constructor builds these
	// once so every public method is O(1) over the snapshot.
	onSite    []database.TeamMember
	onSiteIDs []string
	// poolSize is the number of members who could be in the office
	// for the date: the active members minus the ones who never come
	// on site. The on-site floor is a floor on this pool — the
	// permanently-remote members are never in the room, so they must
	// not inflate it.
	poolSize int
	// poolAway is the number of pool members who are away for the
	// date: on leave or approved for WFH.
	poolAway int
}

// NewCohort issues the three SQL lookups (GetActiveTeamMembers,
// GetLeaveByDate, GetWFHRequestsByDate) and pre-computes the OnSite /
// OnSiteIDs projections. Every Cohort method is then O(1) over the
// in-memory snapshot.
//
// Use this once per (Service, date) and pass the Cohort to any
// downstream function that needs a projection — picker candidate
// selection, settlement floor math, co-presence pair enumeration,
// swap-form dropdown, etc.
func (s *Service) NewCohort(ctx context.Context, date string) (*Cohort, error) {
	members, err := s.db.GetActiveTeamMembers(ctx)
	if err != nil {
		return nil, err
	}

	leaveRecords, err := s.db.GetLeaveByDate(ctx, date)
	if err != nil {
		return nil, err
	}
	onLeave := make(map[string]struct{}, len(leaveRecords))
	for i := range leaveRecords {
		onLeave[leaveRecords[i].MemberID] = struct{}{}
	}

	approvedWFH, err := s.db.GetWFHRequestsByDate(ctx, date)
	if err != nil {
		return nil, err
	}
	approvedIDs := make(map[string]struct{}, len(approvedWFH))
	requestedIDs := make(map[string]struct{}, len(approvedWFH))
	for i := range approvedWFH {
		requestedIDs[approvedWFH[i].MemberID] = struct{}{}
		if approvedWFH[i].Status == database.WFHStatusApproved {
			approvedIDs[approvedWFH[i].MemberID] = struct{}{}
		}
	}

	// Who is at home is the shared rule (database.AtHomeMemberIDs):
	// the dashboard, the API, the leave guidance, the calendar feed
	// and the cohort all answer it the same way.
	atHome := database.AtHomeMemberIDs(members, date, approvedWFH, onLeave)

	c := &Cohort{
		Date:        date,
		All:         members,
		OnLeave:     onLeave,
		ApprovedWFH: approvedIDs,
		RequestedOn: requestedIDs,
		AtHome:      atHome,
	}
	c.precomputeOnSite()
	return c, nil
}

// precomputeOnSite walks c.All to build the PermanentWFH and Exempt
// sets and the pre-computed onSite / onSiteIDs projections. Extracted
// from NewCohort to keep the constructor's cyclomatic complexity under
// the 10-branch budget.
func (c *Cohort) precomputeOnSite() {
	permanent := make(map[string]struct{}, len(c.All))
	exempt := make(map[string]struct{}, len(c.All))
	onSite := make([]database.TeamMember, 0, len(c.All))
	onSiteIDs := make([]string, 0, len(c.All))
	for i := range c.All {
		m := &c.All[i]
		if m.IsExemptFromAssignment {
			exempt[m.ID] = struct{}{}
		}
		if m.IsPermanentWFH {
			permanent[m.ID] = struct{}{}
			continue
		}
		c.poolSize++
		_, onLeave := c.OnLeave[m.ID]
		_, home := c.AtHome[m.ID]
		if onLeave || home {
			c.poolAway++
			continue
		}
		onSite = append(onSite, *m)
		onSiteIDs = append(onSiteIDs, m.ID)
	}
	c.PermanentWFH = permanent
	c.Exempt = exempt
	c.onSite = onSite
	c.onSiteIDs = onSiteIDs
}

// PoolSize returns the number of members who could be in the office
// for the date: the active members minus the ones who never come on
// site. The on-site floor is computed against this pool — the
// permanently-remote members are never in the room, so counting them
// in the floor would demand more people than the office can hold.
func (c *Cohort) PoolSize() int {
	return c.poolSize
}

// PoolAway returns the number of pool members who are away for the
// date: on leave or at home (by the shared rule). The members who
// never come on site are not in the pool, so their rows do not
// count here.
func (c *Cohort) PoolAway() int {
	return c.poolAway
}

// OnSite returns the active members who are NOT on leave, NOT
// permanent WFH, and NOT at home for this date (by the shared
// rule) — i.e. the people who would be in the office today.
// Order matches the underlying GetActiveTeamMembers order so
// pickers that rely on alphabetical tiebreaking get the same
// result.
func (c *Cohort) OnSite() []database.TeamMember {
	return c.onSite
}

// OnSiteIDs is the ID projection of OnSite, used by the
// co-presence writer to enumerate C(n, 2) pairs and by the picker
// to filter the co-presence SQL's IN list.
func (c *Cohort) OnSiteIDs() []string {
	return c.onSiteIDs
}

// PickerCohortIDs returns the first n member IDs that the
// picker's co-presence score uses as the comparison set. Unlike
// OnSiteIDs, this projection does NOT subtract approved WFH —
// the co-presence score is about long-term team connection, so
// approved-WFH members remain in the cohort (they're still
// team members who are typically on-site other days). On-leave
// and permanent-WFH members ARE subtracted, matching the
// previous Service.pickerCohortIDs implementation exactly so
// the picker migration is behavior-identical.
func (c *Cohort) PickerCohortIDs(n int) []string {
	out := make([]string, 0, n)
	for i := range c.All {
		id := c.All[i].ID
		if _, onLeave := c.OnLeave[id]; onLeave {
			continue
		}
		if _, permanent := c.PermanentWFH[id]; permanent {
			continue
		}
		out = append(out, id)
		if len(out) >= n {
			break
		}
	}
	return out
}

// Candidates returns the active members who could be assigned WFH:
// NOT permanent WFH, NOT exempt from assignment, NOT on leave, NOT
// at home for that date (by the shared rule), and NOT already
// carrying a row for that date (whatever its status — approved,
// pending, denied or withdrawn: a row exists, so the picker cannot
// insert one). This is the picker's candidate pool. Order matches
// the underlying GetActiveTeamMembers order.
func (c *Cohort) Candidates() []database.TeamMember {
	out := make([]database.TeamMember, 0, len(c.All))
	for i := range c.All {
		m := &c.All[i]
		if m.IsPermanentWFH {
			continue
		}
		if m.IsExemptFromAssignment {
			continue
		}
		if _, onLeave := c.OnLeave[m.ID]; onLeave {
			continue
		}
		if _, requested := c.RequestedOn[m.ID]; requested {
			continue
		}
		// A member who is at home that day is not in the office, so
		// sending them home frees no seat: the pick would not move
		// the on-site count and would cost them a quota day.
		if _, home := c.AtHome[m.ID]; home {
			continue
		}
		out = append(out, *m)
	}
	return out
}

// EligibleSwapTargets returns the active members who could swap
// onto this date: NOT the requester, NOT on leave, NOT at home
// today (by the shared rule), NOT exempt, and NOT permanent WFH.
// Mirrors the picker's candidate filter plus the requester
// exclusion. Order matches the underlying GetActiveTeamMembers
// order.
func (c *Cohort) EligibleSwapTargets(requesterID string) []database.TeamMember {
	out := make([]database.TeamMember, 0, len(c.All))
	for i := range c.All {
		m := &c.All[i]
		if m.ID == requesterID {
			continue
		}
		if m.IsPermanentWFH {
			continue
		}
		if m.IsExemptFromAssignment {
			continue
		}
		if _, onLeave := c.OnLeave[m.ID]; onLeave {
			continue
		}
		if _, home := c.AtHome[m.ID]; home {
			continue
		}
		out = append(out, *m)
	}
	return out
}
