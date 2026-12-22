package web

import (
	"context"
	"sort"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/dates"
)

// buildScheduleMatrix assembles the matrix view-model from a slice
// of presenceDay snapshots. The function is data-oriented and
// intentionally explicit — every cell condition is named, not
// factored into smaller helpers, because the matrix is the
// canonical "who is where today" surface and reviewers need to see
// the entire decision tree at once.
//
//nolint:cyclop // Matrix assembly is data-oriented and intentionally explicit.
func buildScheduleMatrix(presence []presenceDay, floor int) scheduleMatrix {
	memberByID := make(map[string]database.TeamMember)

	for i := range presence {
		day := presence[i]
		for i := range day.Present {
			memberByID[day.Present[i].ID] = day.Present[i]
		}
		for i := range day.WFH {
			memberByID[day.WFH[i].ID] = day.WFH[i]
		}
		for i := range day.Away {
			memberByID[day.Away[i].Member.ID] = day.Away[i].Member
		}
	}

	members := make([]database.TeamMember, 0, len(memberByID))
	for _, member := range memberByID {
		members = append(members, member)
	}
	sort.Slice(members, func(i, j int) bool {
		return members[i].Name < members[j].Name
	})

	days := make([]scheduleMatrixDay, 0, len(presence))
	for i := range presence {
		day := presence[i]
		atWork := len(day.Present)
		days = append(days, scheduleMatrixDay{
			DateISO:     day.DateISO,
			DateDisplay: day.DateDisplay,
			IsToday:     day.IsToday,
			Uncovered:   day.Uncovered,
			AtWorkCount: atWork,
			WFHCount:    len(day.WFH),
			LeaveCount:  len(day.Away),
			// Flag the column when the at-work count has reached
			// the WFH min-onsite floor. The "<=" covers both the
			// "at the floor" case (no more WFH allowed) and the
			// over-WFH case (which shouldn't happen but is a
			// strong signal worth flagging).
			AtWFHFloor: floor > 0 && atWork <= floor,
			// Celebrate when everybody tracked in the matrix is
			// physically on-site: zero WFH rows and zero leave rows
			// combined with at least one present row. The AtWorkCount
			// guard keeps an empty team from rendering as
			// "full team on-site" — holiday/weekend columns in
			// particular carry no rows at all and would otherwise
			// trip this on the wrong day.
			FullTeamOnSite: atWork > 0 && len(day.WFH) == 0 && len(day.Away) == 0,
		})
	}

	rows := make([]scheduleMatrixRow, 0, len(members))
	for _, member := range members {
		row := scheduleMatrixRow{Member: member, Cells: make([]scheduleMatrixCell, 0, len(presence))}
		for i := range presence {
			day := presence[i]
			cell := scheduleMatrixCell{
				Status:    "none",
				Label:     "-",
				IsToday:   day.IsToday,
				DateISO:   day.DateISO,
				DateLabel: day.DateDisplay,
			}

			switch {
			case isAwayMember(day, member.ID):
				cell.Status = "away"
				cell.LeaveType = awayLeaveType(day, member.ID)
				// Differentiate conference leaves on the cell label so
				// the matrix reads "Conference" instead of a generic
				// "Away" when the row is a tagged conference day.
				if cell.LeaveType == database.LeaveTypeConference {
					cell.Label = "Conference"
				} else {
					cell.Label = "Away"
				}
			case isWFHMember(day, member.ID):
				cell.Status = "wfh"
				cell.Label = "WFH"
				// Flag admin-marked WFH so the template renders the
				// chip in the distinct purple-blue color. The flag
				// travels with the cell; the presenceDay owns the
				// authoritative set.
				_, cell.IsAdminMarkedWFH = day.AdminMarkedMemberIDs[member.ID]
			case isPresentMember(day, member.ID):
				cell.Status = "onsite"
				cell.Label = "On-site"
			}

			if day.Assigned != nil && day.Assigned.ID == member.ID {
				cell.Assigned = true
				cell.Swapped = day.AssignedSwapped
				cell.SwapInfo = day.AssignedSwapInfo
			}

			row.Cells = append(row.Cells, cell)
		}
		rows = append(rows, row)
	}

	return scheduleMatrix{Days: days, Rows: rows}
}

func isPresentMember(day presenceDay, memberID string) bool {
	for i := range day.Present {
		if day.Present[i].ID == memberID {
			return true
		}
	}
	return false
}

func isWFHMember(day presenceDay, memberID string) bool {
	for i := range day.WFH {
		if day.WFH[i].ID == memberID {
			return true
		}
	}
	return false
}

func isAwayMember(day presenceDay, memberID string) bool {
	for i := range day.Away {
		if day.Away[i].Member.ID == memberID {
			return true
		}
	}
	return false
}

// awayLeaveType reports the leave_type for the absent member in the
// day, or empty when the member isn't away.
func awayLeaveType(day presenceDay, memberID string) string {
	for i := range day.Away {
		if day.Away[i].Member.ID == memberID {
			return day.Away[i].LeaveType
		}
	}
	return ""
}

// isBusinessDay reports whether the date is a weekday AND not a
// holiday. Used by both the orchestrator (gating the WFH button)
// and the matrix builder (skipping weekends).
func (h *Handler) isBusinessDay(date time.Time) bool {
	if dates.IsWeekend(date) {
		return false
	}

	if h.holidayChecker != nil && h.holidayChecker(date) {
		return false
	}

	return true
}

// tenthBusinessDay returns the day the presence walk reaches for its
// tenth business day.
//
// The walk skips weekends and holidays, so the day is found by
// walking the calendar — the holiday lookup is in memory, so this
// costs nothing. The walk is bounded: a holiday feed that marks
// every day as a holiday must not turn this into an endless loop.
func (h *Handler) tenthBusinessDay(start time.Time) time.Time {
	limit := start.AddDate(0, 0, presenceWalkCap)
	day := start
	for i := range weekDaysCount {
		for !h.isBusinessDay(day) {
			day = day.AddDate(0, 0, 1)
			if day.After(limit) {
				return limit
			}
		}
		if i < weekDaysCount-1 {
			day = day.AddDate(0, 0, 1)
		}
	}
	return day
}

// getUpcomingPresence assembles the per-day presence slices for the
// next weekDaysCount business days from the member list the caller
// already loaded.
func (h *Handler) getUpcomingPresence(ctx context.Context, members []database.TeamMember) ([]presenceDay, error) {
	// UTC: the app's day is the UTC day. The server's local time
	// would start the matrix on tomorrow's date in the hour before
	// midnight UTC on a server east of Greenwich.
	return h.getUpcomingPresenceFrom(ctx, time.Now().UTC(), members)
}

// getAssignedMember picks the assigned member and swap status for a
// given date from the assignments already loaded for the window. It
// returns the member, whether the assignment was swapped, and the
// selected assignment ID.
func getAssignedMember(assignments []database.RotaAssignment, memberMap map[string]database.TeamMember, onLeave map[string]struct{}) (*database.TeamMember, bool, string) {
	// Prioritize cover assignment - they're the one actually doing support.
	for i := range assignments {
		if assignments[i].IsCover {
			if member, ok := memberMap[assignments[i].MemberID]; ok {
				return &member, assignments[i].IsSwapped, assignments[i].ID
			}
		}
	}

	// Fall back to original assignment if no cover — unless the member
	// it names is on leave, in which case nobody is covering the day.
	for i := range assignments {
		if !assignments[i].IsCover {
			if member, ok := memberMap[assignments[i].MemberID]; ok {
				if _, away := onLeave[member.ID]; away {
					return nil, false, ""
				}
				return &member, assignments[i].IsSwapped, assignments[i].ID
			}
		}
	}

	return nil, false, ""
}

// buildPresenceList creates a sorted list of present members
// (everyone minus those on leave).
func buildPresenceList(memberMap map[string]database.TeamMember, onLeave map[string]struct{}) []database.TeamMember {
	present := make([]database.TeamMember, 0, len(memberMap)-len(onLeave))

	for id, member := range memberMap {
		if _, absent := onLeave[id]; absent {
			continue
		}
		present = append(present, member)
	}

	sort.Slice(present, func(i, j int) bool {
		return present[i].Name < present[j].Name
	})

	return present
}

// presenceWalkCap bounds the walk for the presence columns: a year
// of days is far more than the ten the matrix shows, and the walk
// must end even if every day in it is a holiday.
const presenceWalkCap = 366

// leaveStatusCompleted is the status the leave queries treat as
// "no longer a leave" — GetLeaveByDate filters it out, so the
// in-memory grouping filters it out too.

// assignmentsByDate loads the rota assignments for the window once
// and groups them by date.
func (h *Handler) assignmentsByDate(ctx context.Context, start, end string) (map[string][]database.RotaAssignment, error) {
	assignments, err := h.db.GetAssignmentsByDateRange(ctx, start, end)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]database.RotaAssignment)
	for i := range assignments {
		out[assignments[i].Date] = append(out[assignments[i].Date], assignments[i])
	}
	return out, nil
}

// leavesByDate loads the leave records once and groups them by the
// days they cover, the way GetLeaveByDate did for a single day. The
// completed ones are skipped, like that query did.
func (h *Handler) leavesByDate(ctx context.Context, windowStart, windowEnd time.Time) (map[string][]database.LeaveRecord, error) {
	// The window's records only. The query for the whole table
	// existed before this one, and the dashboard paid for a full
	// scan on every page load to use a fortnight of it.
	records, err := h.db.GetLeaveRecordsInRange(ctx,
		windowStart.Format("2006-01-02"), windowEnd.Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	out := make(map[string][]database.LeaveRecord)
	for i := range records {
		rec := records[i]
		// Only the days inside the window are kept.
		from := rec.StartDate
		if from.Before(windowStart) {
			from = windowStart
		}
		to := rec.EndDate
		if to.After(windowEnd) {
			to = windowEnd
		}
		for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
			key := d.Format("2006-01-02")
			out[key] = append(out[key], rec)
		}
	}
	return out, nil
}

// wfhByDate loads the WFH requests for the window once and groups
// them by date.
func (h *Handler) wfhByDate(ctx context.Context, start, end string) (map[string][]database.WFHRequest, error) {
	requests, err := h.db.GetWFHRequestsByDateRange(ctx, start, end)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]database.WFHRequest)
	for i := range requests {
		key := isoDate(requests[i].Date)
		out[key] = append(out[key], requests[i])
	}
	return out, nil
}

// isoDateLength is the length of a YYYY-MM-DD date.
const isoDateLength = 10

// isoDate trims a stored date to its YYYY-MM-DD part. The column
// holds an RFC3339 timestamp when the driver wrote a time.Time
// ("2026-12-01T00:00:00Z") and a plain date otherwise.
func isoDate(raw string) string {
	if len(raw) >= isoDateLength {
		return raw[:isoDateLength]
	}
	return raw
}

// getUpcomingPresenceFrom assembles the per-day presence slices for
// the next weekDaysCount business days starting at start. Combines
// rota assignments, leave, and WFH (approved-explicit +
// recurring-contractual) into a unified presenceDay view per date.
//
// The member list is the caller's: the dashboard loads it once per
// render and hands it down.
//
//nolint:cyclop // Presence assembly coordinates assignment, leave, and WFH sources.
func (h *Handler) getUpcomingPresenceFrom(ctx context.Context, start time.Time, members []database.TeamMember) ([]presenceDay, error) {
	// UTC: the app's day is the UTC day. The start is normalized here
	// so the days below are the UTC days whoever called: a start
	// carrying a local zone would otherwise shift every column.
	start = start.UTC()

	memberMap := make(map[string]database.TeamMember, len(members))
	for _, member := range members {
		memberMap[member.ID] = member
	}

	current := start
	presence := make([]presenceDay, 0, weekDaysCount)

	// The window's first and last day, so the three sources can be
	// fetched once instead of once per day: the dashboard used to
	// run three queries for every day of the matrix.
	//
	// The last day is the tenth BUSINESS day the walk reaches, not a
	// fixed number of calendar days: the walk skips weekends and
	// holidays, so over the Christmas shutdown the tenth business
	// day falls past a 20-day window — and the days it reaches carry
	// no data, so a member who is away is drawn as on-site.
	windowStart := start.Format("2006-01-02")
	windowEnd := h.tenthBusinessDay(start).Format("2006-01-02")
	windowStartTime, _ := time.Parse("2006-01-02", windowStart)
	windowEndTime, _ := time.Parse("2006-01-02", windowEnd)

	assignmentsByDate, err := h.assignmentsByDate(ctx, windowStart, windowEnd)
	if err != nil {
		return nil, err
	}

	// The swap behind an assignment, for the whole window at once:
	// asking per swapped day was three queries a day.
	assignmentIDs := make([]string, 0, len(assignmentsByDate))
	for _, dayAssignments := range assignmentsByDate {
		for _, a := range dayAssignments {
			assignmentIDs = append(assignmentIDs, a.ID)
		}
	}
	swapTooltips := h.swapTooltips(ctx, assignmentIDs)
	leavesByDate, err := h.leavesByDate(ctx, windowStartTime, windowEndTime)
	if err != nil {
		return nil, err
	}
	wfhByDate, err := h.wfhByDate(ctx, windowStart, windowEnd)
	if err != nil {
		return nil, err
	}

	// The walk has a cap, like every other walk in this package: if
	// the holiday feed ever marked every day as a holiday, the loop
	// would never end and the request would hang with a database
	// reader pinned.
	walked := 0
	for len(presence) < weekDaysCount && walked < presenceWalkCap {
		if !h.isBusinessDay(current) {
			current = current.AddDate(0, 0, 1)
			walked++
			continue
		}
		walked++

		dateStr := current.Format("2006-01-02")
		leaveRecords := leavesByDate[dateStr]
		wfhRequests := wfhByDate[dateStr]

		away := make([]presenceLeave, 0, len(leaveRecords))
		onLeave := make(map[string]struct{})
		wfhMemberIDs := make(map[string]struct{}, len(wfhRequests))
		// AdminMarkedMemberIDs is the subset of WFH members whose
		// row was inserted by an admin via /admin/wfh/set. The
		// matrix renders those members' WFH cells in the distinct
		// purple-blue color, separate from the user-requested blue.
		adminMarkedMemberIDs := make(map[string]struct{})
		// explicitNonWFHSet tracks members whose wfh_requests row for
		// this date is in a non-approved status (withdrawn, denied,
		// cancelled, or pending). The IsRecurringWFHOn fallback below
		// must NOT add these members to wfhMemberIDs — an explicit
		// withdrawal or denial must take precedence over the contractual
		// recurring weekday, otherwise self-withdraw is silently undone
		// on the dashboard until the next settlement tick re-materializes
		// the row.
		explicitNonWFHSet := make(map[string]struct{}, len(wfhRequests))
		for i := range leaveRecords {
			leave := &leaveRecords[i]
			member, ok := memberMap[leave.MemberID]
			if !ok {
				continue
			}
			onLeave[leave.MemberID] = struct{}{}
			// Default LeaveType to plain leave so the template's switch
			// doesn't have to special-case an empty value (older rows
			// pre-migration, or anything that ever bypassed validation).
			leaveType := leave.LeaveType
			if leaveType == "" {
				leaveType = database.LeaveTypeLeave
			}
			away = append(away, presenceLeave{Member: member, LeaveType: leaveType})
		}

		// The member on call for the day. The rota's own assignment is
		// the fallback, but when that member is on leave and no cover
		// was found, nobody is covering: the dashboard must not present
		// an absent member as the person on call.
		dayAssignments := assignmentsByDate[dateStr]
		assigned, assignedSwapped, assignedID := getAssignedMember(dayAssignments, memberMap, onLeave)
		uncovered := assigned == nil && len(dayAssignments) > 0
		assignedSwapInfo := ""
		if assignedSwapped {
			assignedSwapInfo = swapTooltips[assignedID]
		}

		for i := range wfhRequests {
			if wfhRequests[i].Status == database.WFHStatusApproved {
				wfhMemberIDs[wfhRequests[i].MemberID] = struct{}{}
				if wfhRequests[i].IsAdminMarked {
					adminMarkedMemberIDs[wfhRequests[i].MemberID] = struct{}{}
				}
			} else {
				explicitNonWFHSet[wfhRequests[i].MemberID] = struct{}{}
			}
		}

		for i := range members {
			if !members[i].IsRecurringWFHOn(current) {
				continue
			}
			// Honor any explicit non-approved decision for this date.
			// Without this guard a self-withdrawn recurring WFH still
			// surfaces as WFH on the dashboard until the next materializer
			// run sees the withdrawn row, leaving the user confused for
			// an unbounded window.
			if _, explicitNonWFH := explicitNonWFHSet[members[i].ID]; explicitNonWFH {
				continue
			}
			wfhMemberIDs[members[i].ID] = struct{}{}
		}

		present := buildPresenceList(memberMap, onLeave)
		onsite := make([]database.TeamMember, 0, len(present))
		wfh := make([]database.TeamMember, 0, len(wfhMemberIDs))
		for i := range present {
			if _, ok := wfhMemberIDs[present[i].ID]; ok {
				wfh = append(wfh, present[i])
				continue
			}
			onsite = append(onsite, present[i])
		}

		sort.Slice(away, func(i, j int) bool {
			return away[i].Member.Name < away[j].Member.Name
		})

		// UTC: the app's day is the UTC day.
		now := time.Now().UTC()
		isToday := current.Year() == now.Year() && current.YearDay() == now.YearDay()

		presence = append(presence, presenceDay{
			DateISO:              dateStr,
			DateDisplay:          current.Format("Mon, Jan 2"),
			IsToday:              isToday,
			Assigned:             assigned,
			AssignedSwapped:      assignedSwapped,
			AssignedSwapInfo:     assignedSwapInfo,
			Uncovered:            uncovered,
			Present:              onsite,
			WFH:                  wfh,
			Away:                 away,
			AdminMarkedMemberIDs: adminMarkedMemberIDs,
		})

		current = current.AddDate(0, 0, 1)
	}

	return presence, nil
}
