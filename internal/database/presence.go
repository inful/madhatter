package database

import "time"

// AtHomeMemberIDs returns the ids of the members who are working from
// home on the given date.
//
// Two things put a member at home: an approved WFH row for that date,
// and a contractual recurring weekday that covers it — the member is
// at home on their contracted day whether or not the materialiser has
// written the row yet.
//
// An explicit decision for that day (a withdrawal, a denial, a
// cancellation) wins over the contractual day: the member said they
// are coming in. A member on leave is away, not at home.
//
// Every surface that answers "who is at home on this day" goes through
// this rule — the dashboard, the API, the leave guidance, the planning
// board and the calendar feed — so they cannot disagree about the
// same day.
//
// rows may hold the requests of any date; the ones for dateStr are the
// ones that count.
func AtHomeMemberIDs(members []TeamMember, dateStr string, rows []WFHRequest, onLeave map[string]struct{}) map[string]struct{} {
	atHome := make(map[string]struct{}, len(members))
	decided := make(map[string]struct{})

	for i := range rows {
		if rows[i].Date != dateStr {
			continue
		}
		if rows[i].Status == WFHStatusApproved {
			atHome[rows[i].MemberID] = struct{}{}
			continue
		}
		decided[rows[i].MemberID] = struct{}{}
	}

	day, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		return atHome
	}
	for i := range members {
		m := &members[i]
		if _, away := onLeave[m.ID]; away {
			continue
		}
		if _, explicit := decided[m.ID]; explicit {
			continue
		}
		if m.IsRecurringWFHOn(day) {
			atHome[m.ID] = struct{}{}
		}
	}
	return atHome
}
