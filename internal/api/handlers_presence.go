package api

import (
	"context"
	"sort"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
)

type GetPresenceTodayOutput struct {
	Body struct {
		Date           string                `json:"date"`
		Support        *database.TeamMember  `json:"support,omitempty"`
		SupportIsCover bool                  `json:"support_is_cover"`
		Present        []database.TeamMember `json:"present"`
		Away           []database.TeamMember `json:"away"`
		WFH            []database.TeamMember `json:"wfh"`
	}
}

func (s *Server) handleGetPresenceToday(ctx context.Context, input *struct{}) (*GetPresenceTodayOutput, error) {
	_ = input
	// UTC: the app's day is the UTC day -- the dashboard, the calendar
	// feeds, the rota engine and the WFH service all work in UTC. On a
	// server in another timezone the local date and the UTC date differ
	// for part of every day, and this endpoint would then answer about
	// a day the rest of the app is not on.
	todayDate := time.Now().UTC()

	// Check authentication.
	if s.authMiddleware == nil {
		return nil, huma.Error503ServiceUnavailable("Authentication not available")
	}
	if _, ok := auth.GetUserFromContext(ctx); !ok {
		return nil, huma.Error401Unauthorized("Authentication required")
	}

	dateStr := todayDate.Format("2006-01-02")

	members, err := s.db.GetActiveTeamMembers(ctx)
	if err != nil {
		return nil, internalError(ctx, "Failed to get team members", err)
	}
	memberMap := mapMembersByID(members)

	leaveRecords, err := s.db.GetLeaveByDate(ctx, dateStr)
	if err != nil {
		return nil, internalError(ctx, "Failed to get leave records", err)
	}

	// Every row for the date, not only the approved ones: the shared
	// rule needs to see the rows that are NOT approved, because an
	// explicit decision (a withdrawal, a denial) is what tells the
	// rule that a member who withdrew their recurring day is coming
	// in. The API used to fetch the approved rows only, so a withdrawn
	// recurring day was invisible here and the member was reported as
	// working from home while the dashboard reported them on site.
	wfhRequests, err := s.db.GetWFHRequestsByDate(ctx, dateStr)
	if err != nil {
		return nil, internalError(ctx, "Failed to get WFH requests", err)
	}

	present, away, wfhMembers := buildPresenceListsWithWFH(members, leaveRecords, wfhRequests, dateStr)

	assignments, err := s.db.GetAssignmentsByDate(ctx, dateStr)
	if err != nil {
		return nil, internalError(ctx, "Failed to get assignments", err)
	}
	support, supportIsCover := selectSupportMember(assignments, memberMap)

	resp := &GetPresenceTodayOutput{}
	resp.Body.Date = dateStr
	resp.Body.Support = support
	resp.Body.SupportIsCover = supportIsCover
	resp.Body.Present = present
	resp.Body.Away = away
	resp.Body.WFH = wfhMembers
	return resp, nil
}

func mapMembersByID(members []database.TeamMember) map[string]database.TeamMember {
	memberMap := make(map[string]database.TeamMember, len(members))
	for _, m := range members {
		memberMap[m.ID] = m
	}
	return memberMap
}

// buildPresenceListsWithWFH partitions active members into present (on-site), away (on leave),
// and WFH (working from home) lists for a given day.
//
// A member is in exactly ONE list: leave wins over WFH. The API used
// to list a member per RECORD, so someone who was on leave and also
// had an approved WFH row for the same day came back in the "away"
// list AND in the "WFH" list -- and out of "present", so the
// headcount did not add up. The calendar feed puts the same member in
// the leave list only.
//
// Who is at home is the shared rule (database.AtHomeMemberIDs): an
// approved row, or a contractual weekday -- unless an explicit
// decision for that day says otherwise. The API keeps its own copy of
// no part of it.
func buildPresenceListsWithWFH(
	members []database.TeamMember,
	leaveRecords []database.LeaveRecord,
	wfhRequests []database.WFHRequest,
	date string,
) (present, away, wfhList []database.TeamMember) {
	memberMap := mapMembersByID(members)

	onLeave := make(map[string]struct{}, len(leaveRecords))
	for i := range leaveRecords {
		onLeave[leaveRecords[i].MemberID] = struct{}{}
	}

	onWFH := database.AtHomeMemberIDs(members, date, wfhRequests, onLeave)

	present = make([]database.TeamMember, 0, len(memberMap))
	away = make([]database.TeamMember, 0, len(memberMap))
	wfhList = make([]database.TeamMember, 0, len(memberMap))
	for id, member := range memberMap {
		switch {
		case isInPresenceSet(onLeave, id):
			away = append(away, member)
		case isInPresenceSet(onWFH, id):
			wfhList = append(wfhList, member)
		default:
			present = append(present, member)
		}
	}

	sort.Slice(present, func(i, j int) bool { return present[i].Name < present[j].Name })
	sort.Slice(away, func(i, j int) bool { return away[i].Name < away[j].Name })
	sort.Slice(wfhList, func(i, j int) bool { return wfhList[i].Name < wfhList[j].Name })

	return present, away, wfhList
}

// isInPresenceSet reports whether the set holds the member.
func isInPresenceSet(set map[string]struct{}, id string) bool {
	_, ok := set[id]
	return ok
}

func selectSupportMember(assignments []database.RotaAssignment, memberMap map[string]database.TeamMember) (*database.TeamMember, bool) {
	// Prioritize cover assignment.
	for i := range assignments {
		if !assignments[i].IsCover {
			continue
		}
		m, ok := memberMap[assignments[i].MemberID]
		if !ok {
			continue
		}
		return &m, true
	}

	// Fall back to original assignment.
	for i := range assignments {
		if assignments[i].IsCover {
			continue
		}
		m, ok := memberMap[assignments[i].MemberID]
		if !ok {
			continue
		}
		return &m, false
	}

	return nil, false
}
