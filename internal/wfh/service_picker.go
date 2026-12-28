package wfh

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/dates"
)

// Picker-internal type used by orderByPickerPriority. The picker
// keys off three fields: periodWFHCount (lowest wins), score
// (lowest wins), and the member's name (alphabetical tiebreaker).
//
// Lives next to AssignWFHForDate so anyone touching the picker
// path has the scoring type in the same file.
type pickerScored struct {
	m              database.TeamMember
	periodWFHCount int
	score          int
}

// AssignWFHForDate is the scheduler entry point for the seat-cap
// picker. It runs only on weekdays that are not holidays, only
// when the picker is feature-on AND assignment-on AND has a
// positive seat cap. All three early-exit guards live on the
// method below so the orchestrator stays under the cyclomatic
// budget.
//
// Step 7 of plans/assigned-wfh-plan.md.
func (s *Service) AssignWFHForDate(ctx context.Context, date string) error {
	if s.pickerDisabled() {
		return nil
	}
	wfhDate, err := time.Parse("2006-01-02", date)
	if err != nil {
		return database.ErrWFHInvalidDate
	}
	if s.pastDateGuard(wfhDate) {
		return nil
	}
	if !s.isPickerActiveOnDate(wfhDate) {
		return nil
	}
	return s.runPicker(ctx, date)
}

// runPicker is the cap-arithmetic + selection + insert path,
// extracted from AssignWFHForDate to keep the orchestrator under
// the cyclomatic-complexity budget. The early-exit guards
// (picker-disabled, past-date, weekend/holiday) live in
// AssignWFHForDate; once those pass, this method does the actual
// work.
func (s *Service) runPicker(ctx context.Context, date string) error {
	cohort, err := s.NewCohort(ctx, date)
	if err != nil {
		return err
	}
	if len(cohort.All) == 0 {
		return nil
	}

	// The day being picked, for the quota period the ranking counts
	// against.
	pickDate, err := time.Parse("2006-01-02", date)
	if err != nil {
		return database.ErrWFHInvalidDate
	}

	onSite := len(cohort.OnSite())
	capLimit := s.cfg.SeatCap
	if onSite <= capLimit {
		return nil
	}
	excess := onSite - capLimit

	// The office must not be emptied below the on-site floor. The
	// cap is a maximum, the floor is a minimum: when the cap sits
	// below the floor, the picker stops at the floor.
	floor := s.MinOnsiteCount(cohort.PoolSize())
	if room := onSite - floor; excess > room {
		excess = max(room, 0)
	}
	if cfgErr := s.cfg.Validate(cohort.PoolSize()); cfgErr != nil {
		slog.Warn("WFH picker: the seat cap is under the on-site floor", "date", date, "error", cfgErr)
	}
	if excess <= 0 {
		return nil
	}

	candidates := cohort.Candidates()
	if excess > len(candidates) {
		s.logCapShortFall(date, excess, len(candidates))
		excess = len(candidates)
	}

	ordered, err := s.orderByPickerPriority(ctx, candidates, cohort, pickDate)
	if err != nil {
		return err
	}
	return s.insertPicks(ctx, date, ordered, excess)
}

// pickerDisabled returns true when the picker is feature-off,
// assignment-off, or has no seat cap configured.
func (s *Service) pickerDisabled() bool {
	return !s.cfg.Enabled || !s.cfg.AssignmentEnabled || s.cfg.SeatCap <= 0
}

// isPickerActiveOnDate returns false for holidays and weekends
// (the cap is meaningless when nobody is scheduled on-site) and
// true otherwise.
func (s *Service) isPickerActiveOnDate(date time.Time) bool {
	if s.db.IsHoliday(date) {
		return false
	}
	return !dates.IsWeekend(date)
}

// logCapShortFall emits the structured slog.Warn for a picker
// run that can't meet the cap.
func (s *Service) logCapShortFall(date string, excess, candidateCount int) {
	if candidateCount == 0 {
		slog.Warn("WFH picker: cap short-fall, no candidates",
			"date", date,
			"excess", excess,
			"candidates", 0,
			"short_by", excess)
		return
	}
	slog.Warn("WFH picker: cap short-fall, candidates insufficient",
		"date", date,
		"excess", excess,
		"candidates", candidateCount,
		"short_by", excess-candidateCount)
}

// insertPicks inserts the chosen picks as origin='assigned',
// status='approved' wfh_requests rows and fires the WFHEvent for
// each so the assigned member is notified.
//
// The loop walks the ordered list until `want` rows have actually
// landed: a candidate who already carries a row for the date cannot
// be inserted (the UNIQUE constraint rejects it), so the candidate is
// skipped — with a log line — and the next one is taken. Stopping at
// the first collision would leave the office over cap for good.
func (s *Service) insertPicks(ctx context.Context, date string, ordered []database.TeamMember, want int) error {
	settledAt := time.Now().UTC()
	landed := 0
	for _, p := range ordered {
		if landed >= want {
			break
		}
		err := s.db.CreateApprovedAssignedWFHRequest(ctx, p.ID, date, settledAt)
		if err != nil {
			if errors.Is(err, database.ErrWFHDuplicateRequest) {
				// The candidate already has a row for this date, so
				// they cannot be picked. Take the next candidate
				// instead of leaving the office over cap.
				slog.Info("WFH picker: candidate already has a row, skipping",
					"member_id", p.ID,
					"date", date)
				continue
			}
			slog.Error("WFH picker: insert failed",
				"member_id", p.ID,
				"date", date,
				"error", err)
			continue
		}
		landed++
		// Fire the notifier so the assigned member is told. Old
		// status is empty (no row existed); new status is
		// approved. Actor is "system" so the email can
		// distinguish picker-assigned rows from admin marks.
		req := database.WFHRequest{
			ID:       "assigned-" + date + "-" + p.ID,
			MemberID: p.ID,
			Date:     date,
			Status:   database.WFHStatusApproved,
			Origin:   "assigned",
		}
		s.fireWFHStateChanged(ctx, req, "", database.WFHStatusApproved, "system")
	}
	return nil
}

// orderByPickerPriority sorts the candidate pool by
// (periodWFHCount ASC, score ASC, name ASC).
//
//   - periodWFHCount: voluntary WFHs in the current period. Uses
//     GetWFHRequestsVoluntaryInPeriod (filters origin != 'assigned')
//     so Assigned WFHs don't burn quota — matches the user-facing
//     promise.
//   - score: co-presence tiebreaker. Higher score = the picker
//     keeps the candidate on-site more. Lower score = picked first.
//     Scored in calendar days since the candidate's last co-presence
//     with the would-be on-site cohort (the picker computes
//     onSiteCohort before sorting). NULL → horizon_days + 1
//     (history-clamp sentinel — see section 4 of
//     plans/assigned-wfh-plan.md, "Sentinel and history-clamp").
//   - name: deterministic alphabetical tiebreaker.
//
// Co-presence is gated on cfg.CoPresenceEnabled. When false, every
// candidate scores horizon_days + 1 (the sentinel) and the picker
// degenerates to (periodWFHCount, name).
func (s *Service) orderByPickerPriority(ctx context.Context, candidates []database.TeamMember, cohort *Cohort, date time.Time) ([]database.TeamMember, error) {
	scored, err := s.scoreCandidates(ctx, candidates, cohort, date)
	if err != nil {
		return nil, err
	}
	sortScored(scored)
	out := make([]database.TeamMember, len(scored))
	for i := range scored {
		out[i] = scored[i].m
	}
	return out, nil
}

// scoreCandidates computes periodWFHCount and the co-presence
// score for each candidate. Extracted from orderByPickerPriority
// to keep that function's cyclomatic complexity under the
// 10-branch budget.
//
// The period is the one the day being picked falls in, not the one
// today falls in. The settlement runs the picker for every day of its
// window, and with a 7-day period roughly half of those days belong
// to the next one: ranking those days by this period's usage picked
// the wrong people.
func (s *Service) scoreCandidates(ctx context.Context, candidates []database.TeamMember, cohort *Cohort, date time.Time) ([]pickerScored, error) {
	nowUTC := time.Now().UTC()
	start, end, err := s.ComputePeriodBounds(date)
	if err != nil {
		return nil, err
	}
	startStr := start.Format("2006-01-02")
	endStr := end.Format("2006-01-02")

	cohortIDs := cohort.PickerCohortIDs(coPresenceCohortCap)
	horizonStart := nowUTC.AddDate(0, 0, -s.cfg.CoPresenceHorizonDays)

	scored := make([]pickerScored, len(candidates))
	// One query for the whole team: the score needs each candidate's
	// used-day count, and asking per candidate was one query per
	// candidate, per date.
	usedByMember, err := s.db.CountVoluntaryWFHDaysByMemberInPeriod(ctx, startStr, endStr)
	if err != nil {
		return nil, err
	}

	// The co-presence scores come from one query for the whole team
	// too: asking per candidate was two queries per candidate, per
	// date, on every settlement tick.
	lastSeen, err := s.coPresenceLastSeen(ctx, cohortIDs, horizonStart, nowUTC)
	if err != nil {
		return nil, err
	}

	for i := range candidates {
		score := s.coPresenceScore(candidates[i].ID, lastSeen, nowUTC)
		scored[i] = pickerScored{m: candidates[i], periodWFHCount: usedByMember[candidates[i].ID], score: score}
	}
	return scored, nil
}

// coPresenceLastSeen returns, for every member, the last day they
// were co-present with someone in the cohort. The map is empty when
// co-presence is disabled or the cohort is empty — the caller falls
// back to the sentinel score in that case.
func (s *Service) coPresenceLastSeen(ctx context.Context, cohortIDs []string, horizonStart, nowUTC time.Time) (map[string]time.Time, error) {
	if !s.cfg.CoPresenceEnabled || len(cohortIDs) == 0 {
		// No history to score against: the caller falls back to the
		// sentinel score.
		return map[string]time.Time{}, nil
	}
	return s.db.GetLatestCoPresencePerMember(ctx, cohortIDs, horizonStart, nowUTC)
}

// coPresenceScore returns the calendar-days-since-last-co-presence
// score for candidateID against cohortIDs, with the history-clamp
// applied. Returns horizon+1 when:
//   - co-presence is disabled (kill switch)
//   - the cohort is empty
//   - the candidate has no history within the horizon window
//   - the most-recent co-presence is older than horizon_days
func (s *Service) coPresenceScore(candidateID string, lastSeen map[string]time.Time, nowUTC time.Time) int {
	sentinel := s.cfg.CoPresenceHorizonDays + 1
	last, known := lastSeen[candidateID]
	if !known || last.IsZero() {
		return sentinel
	}
	raw := int(nowUTC.Sub(last).Hours() / dates.HoursPerDay)
	if raw < sentinel {
		return raw
	}
	return sentinel
}

// sortScored orders by (periodWFHCount ASC, score ASC, name ASC).
// The alphabetical tiebreaker keeps the picker deterministic across
// re-runs and across the scheduler / on-demand trigger paths.
func sortScored(scored []pickerScored) {
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].periodWFHCount != scored[j].periodWFHCount {
			return scored[i].periodWFHCount < scored[j].periodWFHCount
		}
		if scored[i].score != scored[j].score {
			return scored[i].score < scored[j].score
		}
		return scored[i].m.Name < scored[j].m.Name
	})
}

// pickerCohortIDs was removed in the Cohort refactor. The picker
// now uses (*Cohort).PickerCohortIDs(n), which preserves the
// previous behavior exactly (active - leave - permanent WFH,
// capped at n, NOT subtracting approved WFH — the co-presence
// score is about long-term team connection, not today's exact
// on-site set).
