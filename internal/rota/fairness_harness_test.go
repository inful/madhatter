package rota

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/require"
)

// The fairness harness.
//
// The point is to *measure*, not to assert: when the rotation
// algorithm changes, this harness prints the same table as before, so
// the effect of the change is visible instead of guessed at. The
// golden files pin the numbers, so a change shows up as a diff in the
// test output, and the invariants catch the changes that would leave
// the rota unfair.
//
//	go test ./internal/rota/ -run TestFairness -v      # the report
//	go test ./internal/rota/ -run TestFairness -update  # accept new numbers
//	go test ./internal/rota/ -bench . -benchmem         # the cost side

// updateGolden rewrites the golden files with the numbers the current
// algorithm produces. Use it when a change to the algorithm is meant.
var updateGolden = flag.Bool("update", false, "rewrite the fairness golden files")

// fairnessScenario is one measurement: the roster, the window, the
// roster changes and the leave pattern, plus the invariants that must
// hold for the result to be fair.
type fairnessScenario struct {
	// Name is the scenario name; it is also the golden file name.
	Name string
	// Roster is the team at the start of the window.
	Roster []string
	// Start and End bound the measured window.
	Start time.Time
	End   time.Time
	// Holidays are the public holidays in the window ("2006-01-02").
	Holidays []string
	// Changes are the roster changes, applied before the segment
	// that starts on the given date.
	Changes []rosterChange
	// Leaves are the absence blocks.
	Leaves []leaveBlock
	// MinSize is the smallest team this scenario is measured at. A
	// scenario that shrinks the team needs room to shrink into.
	MinSize int

	// MaxSpread is the largest difference in *rostered* days between
	// two members of a segment that still counts as fair. With N
	// members and D days, D/N is not an integer, so the best possible
	// spread is 1. The rota itself is fair whatever the leave
	// pattern is.
	MaxSpread int
	// MaxDutySpread is the same bound for the duty: who was actually
	// on call, covers included. It is looser than MaxSpread wherever
	// the covers pile up.
	MaxDutySpread int
	// MaxRun is the longest run of consecutive duty days one member
	// may have. A cover landing next to a member's own day makes 2.
	MaxRun int
	// MaxSkipped is the most working days a member may go without
	// being on duty. A roster change costs the member who was on
	// duty around it one extra turn, so this is a little more than
	// one rotation.
	MaxSkipped int
}

// rosterChange is a change to the team at a point in the window.
type rosterChange struct {
	// On is the date the change takes effect.
	On time.Time
	// Join are the members who join.
	Join []string
	// Leave are the members who leave.
	Leave []string
	// Delete is true when the member leaves for good: their row goes,
	// so their assignments cascade away and the gaps they leave have
	// to be filled. A deactivation keeps the assignments.
	Delete bool
}

// leaveBlock is one member's absence.
type leaveBlock struct {
	Member string
	Start  time.Time
	End    time.Time
}

// fairnessDay is one working day in the window.
type fairnessDay struct {
	// Date is the day.
	Date time.Time
	// OnDuty is who was actually on call.
	OnDuty string
	// Rostered is who the rota had on call.
	Rostered string
	// Cover is true when somebody covered for the rostered member.
	Cover bool
}

// fairnessMember is one member's numbers.
type fairnessMember struct {
	// Name is the member's name.
	Name string
	// Rostered is how many days they were the original on the rota.
	Rostered int
	// OnDuty is how many days they were actually on call, covers
	// included.
	OnDuty int
	// Covers is how many of those days were covers.
	Covers int
	// LongestRun is the longest run of consecutive duty days.
	LongestRun int
	// LongestSkipped is the most working days between two duty days.
	LongestSkipped int
}

// fairnessSegment is a stretch of the window with a constant roster.
type fairnessSegment struct {
	From     time.Time
	To       time.Time
	Roster   []string
	DutyDays int
	// RosteredMin, RosteredMax and RosteredSpread are the fairness of
	// the rota itself: how the days the rota handed out are spread
	// across the team. The rota is fair whatever the leave pattern
	// is.
	RosteredMin    int
	RosteredMax    int
	RosteredSpread int
	// DutyMin, DutyMax and DutySpread are the fairness of the duty:
	// who was actually on call, covers included. The covers decide
	// this one.
	DutyMin    int
	DutyMax    int
	DutySpread int
	// FairShare is the duty days each member would get if the days
	// were spread evenly.
	FairShare float64
}

// fairnessResult is everything one scenario measured.
type fairnessResult struct {
	Scenario    string
	Window      string
	WorkingDays int
	Members     []fairnessMember
	Segments    []fairnessSegment
	LongestRun  int
	LongestSkip int
}

// fairnessTeamSizes are the team sizes the scenarios are measured at.
//
// The rota is a slot list modulo the team size, and so is the cover
// rotation, so the size can change the behavior: a rotation that
// freezes at one size rotates at another. The sizes cover the small
// teams, the sizes around the half-way point, and the sizes a team is
// actually at.
func fairnessTeamSizes() []int {
	return []int{2, 3, 4, 5, 6, 8, 10, 12, 13}
}

// fairnessTeamNames is the pool of names the teams are made of, in
// alphabetical order. "Aaron" is not in it: the join scenario adds
// him, and he has to sort before everybody else for that scenario to
// be the interesting one.
func fairnessTeamNames() []string {
	return []string{
		"Alice", "Bob", "Carol", "Dave", "Erin", "Frank", "Grace",
		"Heidi", "Ivan", "Judy", "Karl", "Lena", "Moe",
	}
}

// fairnessScenarios are the fixtures the harness measures, for a team
// of the given size.
//
// They are the cases that decide whether the delegation is fair: a
// steady team, a team with holidays in the window, a team that grows,
// a team that shrinks, a team that churns, and a team where people
// take leave and somebody else has to cover.
func fairnessScenarios(teamSize int) []fairnessScenario {
	year := func(month time.Month, day int) time.Time {
		return time.Date(2024, month, day, 0, 0, 0, 0, time.UTC)
	}
	mid := time.Date(2024, 7, 1, 0, 0, 0, 0, time.UTC)
	team := fairnessTeamNames()[:teamSize]

	// The fair spacing between two of a member's days is the team
	// size in working days. A roster change costs the member it
	// passes over one extra turn, so the wait can run to about two
	// rotations. The rota's own spread is 1 at every size: the days
	// divided by the team are not a whole number.
	spacing := teamSize
	leaveDays := weekdayCount(year(time.March, 4), year(time.March, 29))
	// The covers of a long leave all land on one person, so the duty
	// spread grows as the team shrinks.
	frozenCovers := 2 * ((leaveDays + teamSize - 1) / teamSize)
	// A team of three or two has no alternative for a cover: every
	// other member is on duty the day before or the day after, so a
	// run of two days is the best the picker can do.
	coverRun := 1
	if teamSize < 4 {
		coverRun = 2
	}

	return []fairnessScenario{
		{
			Name:          "steady",
			Roster:        team,
			Start:         year(time.January, 1),
			End:           year(time.December, 31),
			MaxSpread:     1,
			MaxDutySpread: 1,
			MaxRun:        1,
			MaxSkipped:    spacing - 1,
		},
		{
			Name:   "holidays",
			Roster: team,
			Start:  year(time.January, 1),
			End:    year(time.December, 31),
			// A full holiday week in the middle of the window: a week
			// with no duty days must not consume a rotation slot.
			Holidays: []string{
				"2024-01-01", "2024-01-02", "2024-01-03", "2024-01-04", "2024-01-05",
				"2024-03-29", "2024-04-01", "2024-05-01", "2024-12-24", "2024-12-25",
			},
			MaxSpread:     1,
			MaxDutySpread: 1,
			MaxRun:        1,
			MaxSkipped:    spacing - 1,
		},
		{
			Name:   "join",
			Roster: team,
			Start:  year(time.January, 1),
			End:    time.Date(2025, 6, 30, 0, 0, 0, 0, time.UTC),
			// Aaron sorts before Alice, so every slot after him shifts.
			Changes: []rosterChange{
				{On: mid, Join: []string{"Aaron"}},
			},
			MaxSpread: 1,
			// The rota follows the member, not the slot, so a join
			// does not hand anybody a second day in a row.
			MaxDutySpread: 1,
			MaxRun:        1,
			MaxSkipped:    spacing + 1,
		},
		{
			Name:   "leave",
			Roster: team,
			Start:  year(time.January, 1),
			End:    time.Date(2025, 6, 30, 0, 0, 0, 0, time.UTC),
			Changes: []rosterChange{
				{On: mid, Leave: []string{"Bob"}},
			},
			MaxSpread:     1,
			MaxDutySpread: 1,
			MaxRun:        1,
			MaxSkipped:    2*spacing - 1,
			MinSize:       3,
		},
		{
			Name:   "hole",
			Roster: team,
			Start:  year(time.January, 1),
			End:    year(time.December, 31),
			// Bob is deleted in the middle of the window. His
			// assignments cascade away and the gaps are refilled:
			// the refilled days are derived from the rotation
			// anchor, which still knows the old team size.
			Changes: []rosterChange{
				{On: mid, Leave: []string{"Bob"}, Delete: true},
			},
			// The days the deleted member had are gone from the
			// rota and the members who are left pick them up, so
			// the spread is two rather than one. A pair of
			// consecutive duty days is the scar's cost: the days
			// around the gap were written before the team changed,
			// so their phase and the rotation's no longer agree.
			MaxSpread:     2,
			MaxDutySpread: 2,
			MaxRun:        2,
			MaxSkipped:    spacing - 1,
			MinSize:       3,
		},
		{
			Name:          "churn",
			Roster:        team,
			Start:         year(time.January, 1),
			End:           year(time.December, 31),
			Changes:       churnChanges(year(time.March, 1), team),
			MaxSpread:     1,
			MaxDutySpread: 1,
			MaxRun:        1,
			MaxSkipped:    2*spacing - 2,
			MinSize:       3,
		},
		{
			Name:   "covers",
			Roster: team,
			Start:  year(time.January, 1),
			End:    year(time.December, 31),
			// One member away per week, so somebody always can cover.
			Leaves:        staggeredLeaves(year(time.March, 4), team),
			MaxSpread:     1,
			MaxDutySpread: 3,
			MaxRun:        coverRun,
			MaxSkipped:    2*spacing + 2,
			MinSize:       3,
		},
		{
			Name:   "longleave",
			Roster: team,
			Start:  year(time.March, 4),
			End:    year(time.March, 29),
			// One member away for a month: the covers for the days
			// the rota gave them pile onto one colleague, because the
			// cover rotation advances by one working day per cover and
			// the covers fall a whole week apart.
			Leaves: []leaveBlock{{
				Member: "Alice",
				Start:  year(time.March, 4),
				End:    year(time.March, 29),
			}},
			MaxSpread: 1,
			// The rota is fair: 20 duty days over N members is 20/N
			// each. The duty is not: the covers all land on one
			// person, so one member carries the whole absence.
			MaxDutySpread: frozenCovers,
			MaxRun:        coverRun,
			MaxSkipped:    spacing - 1,
			MinSize:       3,
		},
	}
}

// weekdayCount is the number of weekdays between two dates, both
// inclusive.
func weekdayCount(from, to time.Time) int {
	n := 0
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			n++
		}
	}
	return n
}

// churnChanges is one member leaving and one joining every two
// months, so the team keeps its size.
func churnChanges(from time.Time, roster []string) []rosterChange {
	current := append([]string{}, roster...)
	changes := make([]rosterChange, 0, 6)
	for i := range 6 {
		leaver := current[0]
		newName := fmt.Sprintf("Zoe%d", i+1)
		current = append(current[1:], newName)
		changes = append(changes, rosterChange{
			On:    from.AddDate(0, 2*i, 0),
			Join:  []string{newName},
			Leave: []string{leaver},
		})
	}
	return changes
}

// staggeredLeaves gives each member a different week off.
func staggeredLeaves(from time.Time, team []string) []leaveBlock {
	blocks := make([]leaveBlock, 0, len(team))
	for i, name := range team {
		start := from.AddDate(0, 0, i*7)
		blocks = append(blocks, leaveBlock{
			Member: name,
			Start:  start,
			End:    start.AddDate(0, 0, 4),
		})
	}
	return blocks
}

// TestFairnessScenarios measures every scenario at every team size,
// checks the invariants, and compares the report against the golden
// file for that size.
func TestFairnessScenarios(t *testing.T) {
	for _, size := range fairnessTeamSizes() {
		t.Run(fmt.Sprintf("team%d", size), func(t *testing.T) {
			report := &strings.Builder{}
			for _, sc := range fairnessScenarios(size) {
				if size < sc.MinSize {
					continue
				}
				result := runFairnessScenario(t, sc)

				// The invariants.
				for _, seg := range result.Segments {
					require.LessOrEqualf(t, seg.RosteredSpread, sc.MaxSpread,
						"the rota is not fair in %s..%s: min %d, max %d, spread %d",
						seg.From.Format("2006-01-02"), seg.To.Format("2006-01-02"),
						seg.RosteredMin, seg.RosteredMax, seg.RosteredSpread)
					require.LessOrEqualf(t, seg.DutySpread, sc.MaxDutySpread,
						"the duty is not fair in %s..%s: min %d, max %d, spread %d (fair share %.1f)",
						seg.From.Format("2006-01-02"), seg.To.Format("2006-01-02"),
						seg.DutyMin, seg.DutyMax, seg.DutySpread, seg.FairShare)
				}
				require.LessOrEqualf(t, result.LongestRun, sc.MaxRun,
					"somebody was on duty %d working days in a row", result.LongestRun)
				require.LessOrEqualf(t, result.LongestSkip, sc.MaxSkipped,
					"somebody went %d working days without being on duty", result.LongestSkip)

				fmt.Fprintf(report, "\n%s", result.Report())
			}

			// The golden file: the numbers as they stand today.
			golden := filepath.Join("testdata", fmt.Sprintf("fairness_team%d.txt", size))
			if *updateGolden {
				require.NoError(t, os.MkdirAll(filepath.Dir(golden), 0o750))
				require.NoError(t, os.WriteFile(golden, []byte(report.String()), 0o600))
				t.Logf("wrote %s", golden)
				return
			}
			//nolint:gosec // The path is a fixed name under testdata.
			want, err := os.ReadFile(golden)
			require.NoError(t, err, "missing golden file %s — run with -update to create it", golden)
			require.Equal(t, string(want), report.String(),
				"the rota changed:\n%s\n(run with -update if the change is intended)",
				firstDifference(string(want), report.String()))
		})
	}
}

// TestFairnessReport prints every scenario's report, at every team
// size, without the golden comparison. This is the measurement view:
// run it before and after a change to the algorithm and compare the
// two.
//
//	go test ./internal/rota/ -run TestFairnessReport -v
func TestFairnessReport(t *testing.T) {
	for _, size := range fairnessTeamSizes() {
		for _, sc := range fairnessScenarios(size) {
			if size < sc.MinSize {
				continue
			}
			result := runFairnessScenario(t, sc)
			t.Logf("\nteam of %d\n%s", size, result.Report())
		}
	}
}

// BenchmarkScheduleGeneration measures the cost of generating a year
// of schedule, so both sides of an algorithm change — its effect on
// fairness and its cost — are on the table.
func BenchmarkScheduleGeneration(b *testing.B) {
	ctx := context.Background()
	from := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2024, 12, 31, 0, 0, 0, 0, time.UTC)

	for b.Loop() {
		b.StopTimer()
		db, err := database.New(":memory:")
		require.NoError(b, err)
		engine := NewEngine(db)
		for _, name := range []string{"Alice", "Bob", "Carol", "Dave", "Erin"} {
			_, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
			require.NoError(b, err)
		}
		b.StartTimer()

		require.NoError(b, engine.GenerateSchedule(ctx, from, to))

		b.StopTimer()
		require.NoError(b, db.Close())
		b.StartTimer()
	}
}

// runFairnessScenario builds the world the scenario describes and
// measures it.
func runFairnessScenario(t *testing.T, sc fairnessScenario) fairnessResult {
	t.Helper()

	db, cleanup := setupTestDB(t)
	t.Cleanup(cleanup)

	ids, leaveIDs := buildScenario(t, sc, db)
	generateScenario(t, sc, db, ids, leaveIDs)

	return measureFairness(t, sc, db, ids)
}

// buildScenario adds the roster and the leave blocks, and returns the
// member ids and the leave ids.
func buildScenario(t *testing.T, sc fairnessScenario, db *database.DB) (map[string]string, []string) {
	t.Helper()
	ctx := context.Background()

	ids := map[string]string{}
	for _, name := range sc.Roster {
		id, err := db.AddTeamMember(ctx, name, strings.ToLower(name)+"@example.com", nil)
		require.NoError(t, err)
		ids[name] = id
	}

	leaveIDs := make([]string, 0, len(sc.Leaves))
	for _, l := range sc.Leaves {
		id, err := db.CreateLeaveRecord(ctx, ids[l.Member],
			l.Start.Format("2006-01-02"), l.End.Format("2006-01-02"), database.LeaveTypeLeave)
		require.NoError(t, err)
		leaveIDs = append(leaveIDs, id)
	}
	return ids, leaveIDs
}

// generateScenario writes the schedule, segment by segment, with the
// roster each segment has, and reconciles the leaves. It returns the
// roster at the end of the window.
func generateScenario(t *testing.T, sc fairnessScenario, db *database.DB, ids map[string]string, leaveIDs []string) {
	t.Helper()
	ctx := context.Background()

	engine := NewEngine(db)
	maintenance := NewScheduleMaintenance(db)
	holidays := map[string]bool{}
	for _, d := range sc.Holidays {
		holidays[d] = true
	}
	checker := func(d time.Time) bool { return holidays[d.Format("2006-01-02")] }
	engine.SetHolidayChecker(checker)
	maintenance.SetHolidayChecker(checker)

	roster := append([]string{}, sc.Roster...)
	segments := splitSegments(sc)
	for i := range segments {
		seg := &segments[i]
		roster = applyRosterChanges(t, sc, db, ids, roster, seg.From)
		require.NoError(t, engine.GenerateSchedule(ctx, seg.From, seg.To))
	}

	// A deleted member leaves holes in the schedule. The gaps are
	// filled afterwards, the way the team-change handler does it.
	for _, change := range sc.Changes {
		if !change.Delete {
			continue
		}
		_, err := maintenance.GenerateMissingDays(ctx, sc.Start, sc.End)
		require.NoError(t, err)
	}

	// The leaves are reconciled afterwards, the way the leave flow
	// does it.
	for _, id := range leaveIDs {
		require.NoError(t, maintenance.HandleLeaveChange(ctx, id))
	}
}

// applyRosterChanges applies the roster changes that take effect on a
// date, and returns the roster afterwards.
func applyRosterChanges(t *testing.T, sc fairnessScenario, db *database.DB, ids map[string]string, roster []string, on time.Time) []string {
	t.Helper()
	ctx := context.Background()

	for _, change := range sc.Changes {
		if !change.On.Equal(on) {
			continue
		}
		for _, name := range change.Leave {
			if change.Delete {
				// The member is deleted outright: their assignments
				// cascade away and the gaps are filled afterwards,
				// the way the team-change handler does it. They are
				// also dropped from the measurement: they are no
				// longer on the team, so their days are not the
				// rota's.
				require.NoError(t, db.DeleteTeamMember(ctx, ids[name]))
				delete(ids, name)
			} else {
				require.NoError(t, db.GetQueries().DeactivateTeamMember(ctx, ids[name]))
			}
			roster = removeName(roster, name)
		}
		for _, name := range change.Join {
			id, err := db.AddTeamMember(ctx, name, strings.ToLower(name)+"@example.com", nil)
			require.NoError(t, err)
			ids[name] = id
			roster = append(roster, name)
		}
	}
	return roster
}

// splitSegments cuts the window where the roster changes.
func splitSegments(sc fairnessScenario) []fairnessSegment {
	bounds := []time.Time{sc.Start}
	for _, change := range sc.Changes {
		if change.On.After(sc.Start) && change.On.Before(sc.End) {
			bounds = append(bounds, change.On)
		}
	}
	sort.Slice(bounds, func(i, j int) bool { return bounds[i].Before(bounds[j]) })

	segments := make([]fairnessSegment, 0, len(bounds))
	for i := range bounds {
		seg := fairnessSegment{From: bounds[i], To: sc.End}
		if i+1 < len(bounds) {
			seg.To = bounds[i+1].AddDate(0, 0, -1)
		}
		segments = append(segments, seg)
	}
	return segments
}

// removeName drops a name from the roster.
func removeName(roster []string, name string) []string {
	out := make([]string, 0, len(roster))
	for _, n := range roster {
		if n != name {
			out = append(out, n)
		}
	}
	return out
}

// measureFairness walks the window and counts what happened.
func measureFairness(t *testing.T, sc fairnessScenario, db *database.DB, ids map[string]string) fairnessResult {
	t.Helper()

	days, workingDays := collectDays(t, sc, db, ids)
	members := measureMembers(days, ids)

	result := fairnessResult{
		Scenario:    sc.Name,
		Window:      fmt.Sprintf("%s .. %s", sc.Start.Format("2006-01-02"), sc.End.Format("2006-01-02")),
		WorkingDays: workingDays,
		Members:     members,
		Segments:    measureSegments(days, sc),
	}
	for _, m := range members {
		if m.LongestRun > result.LongestRun {
			result.LongestRun = m.LongestRun
		}
		if m.LongestSkipped > result.LongestSkip {
			result.LongestSkip = m.LongestSkipped
		}
	}
	return result
}

// collectDays is the duty roster of every working day in the window.
func collectDays(t *testing.T, sc fairnessScenario, db *database.DB, ids map[string]string) ([]fairnessDay, int) {
	t.Helper()
	ctx := context.Background()

	days := []fairnessDay{}
	for d := sc.Start; !d.After(sc.End); d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		if slices.Contains(sc.Holidays, d.Format("2006-01-02")) {
			continue
		}
		assignments, err := db.GetAssignmentsByDate(ctx, d.Format("2006-01-02"))
		require.NoError(t, err)
		if len(assignments) == 0 {
			continue
		}

		entry := fairnessDay{Date: d}
		for _, a := range assignments {
			name := nameFor(ids, a.MemberID)
			if a.IsCover {
				entry.OnDuty = name
				entry.Cover = true
				continue
			}
			entry.Rostered = name
			if entry.OnDuty == "" {
				entry.OnDuty = name
			}
		}
		days = append(days, entry)
	}
	return days, len(days)
}

// measureMembers counts what each member did.
func measureMembers(days []fairnessDay, ids map[string]string) []fairnessMember {
	members := make([]fairnessMember, 0, len(ids))
	for _, name := range memberOrder(ids) {
		members = append(members, countMember(days, name))
	}
	return members
}

// countMember counts one member's duty days, covers, longest run of
// consecutive duty days and longest gap between two duty days.
func countMember(days []fairnessDay, name string) fairnessMember {
	m := fairnessMember{Name: name}
	run, lastDuty := 0, -1
	for i, d := range days {
		if d.Rostered == name {
			m.Rostered++
		}
		if d.OnDuty != name {
			continue
		}
		m.OnDuty++
		if d.Cover {
			m.Covers++
		}
		if lastDuty >= 0 && i-lastDuty == 1 {
			run++
		} else {
			run = 1
		}
		if run > m.LongestRun {
			m.LongestRun = run
		}
		if lastDuty >= 0 && i-lastDuty-1 > m.LongestSkipped {
			m.LongestSkipped = i - lastDuty - 1
		}
		lastDuty = i
	}
	return m
}

// measureSegments is the fairness inside every stretch with a
// constant roster.
func measureSegments(days []fairnessDay, sc fairnessScenario) []fairnessSegment {
	segments := splitSegments(sc)
	for i := range segments {
		seg := &segments[i]
		seg.Roster = rosterAt(sc, seg.From)

		duty := map[string]int{}
		rostered := map[string]int{}
		for _, d := range days {
			if d.Date.Before(seg.From) || d.Date.After(seg.To) {
				continue
			}
			duty[d.OnDuty]++
			rostered[d.Rostered]++
			seg.DutyDays++
		}

		seg.DutyMin, seg.DutyMax = spreadOf(seg.Roster, duty)
		seg.DutySpread = seg.DutyMax - seg.DutyMin
		seg.RosteredMin, seg.RosteredMax = spreadOf(seg.Roster, rostered)
		seg.RosteredSpread = seg.RosteredMax - seg.RosteredMin
		if len(seg.Roster) > 0 {
			seg.FairShare = float64(seg.DutyDays) / float64(len(seg.Roster))
		}
	}
	return segments
}

// spreadOf is the lowest and the highest count among the members of
// a roster.
func spreadOf(roster []string, counts map[string]int) (int, int) {
	low, high := -1, 0
	for _, name := range roster {
		c := counts[name]
		if low < 0 || c < low {
			low = c
		}
		if c > high {
			high = c
		}
	}
	if low < 0 {
		low = 0
	}
	return low, high
}

// rosterAt is the roster in force at a date: the starting roster,
// minus the members who left by then, plus the ones who joined.
//
// A member who was deleted outright is not in the roster at any date:
// their assignments are gone, so the days they had are nobody's.
func rosterAt(sc fairnessScenario, at time.Time) []string {
	roster := append([]string{}, sc.Roster...)
	for _, change := range sc.Changes {
		for _, name := range change.Leave {
			if change.Delete {
				roster = removeName(roster, name)
			}
		}
		if change.On.After(at) {
			continue
		}
		for _, name := range change.Leave {
			if !change.Delete {
				roster = removeName(roster, name)
			}
		}
		roster = append(roster, change.Join...)
	}
	return roster
}

// Report is the measurement, as text: the table to read before and
// after a change.
func (r fairnessResult) Report() string {
	out := &strings.Builder{}
	fmt.Fprintf(out, "scenario: %s\n", r.Scenario)
	fmt.Fprintf(out, "window:   %s   working days: %d   members seen: %d\n",
		r.Window, r.WorkingDays, len(r.Members))
	fmt.Fprintf(out, "\n")
	fmt.Fprintf(out, "  %-10s %9s %9s %7s %12s %13s\n",
		"member", "on duty", "rostered", "covers", "longest run", "longest skip")
	for _, m := range r.Members {
		fmt.Fprintf(out, "  %-10s %9d %9d %7d %12d %13d\n",
			m.Name, m.OnDuty, m.Rostered, m.Covers, m.LongestRun, m.LongestSkipped)
	}
	fmt.Fprintf(out, "\n")
	fmt.Fprintf(out, "  segments (roster constant within each):\n")
	for i := range r.Segments {
		s := &r.Segments[i]
		fmt.Fprintf(out, "    %s .. %s  roster %d  duty days %d  fair share %.1f\n",
			s.From.Format("2006-01-02"), s.To.Format("2006-01-02"), len(s.Roster),
			s.DutyDays, s.FairShare)
		fmt.Fprintf(out, "      rostered: min %d  max %d  spread %d    duty: min %d  max %d  spread %d\n",
			s.RosteredMin, s.RosteredMax, s.RosteredSpread,
			s.DutyMin, s.DutyMax, s.DutySpread)
	}
	fmt.Fprintf(out, "\n  longest run %d working day(s)   longest skip %d working day(s)\n",
		r.LongestRun, r.LongestSkip)
	return out.String()
}

// firstDifference describes where two reports start to differ.
func firstDifference(want, got string) string {
	wantLines := strings.Split(want, "\n")
	gotLines := strings.Split(got, "\n")
	for i := range wantLines {
		if i >= len(gotLines) {
			return fmt.Sprintf("line %d: the golden file has %q, the run stopped there",
				i+1, wantLines[i])
		}
		if wantLines[i] != gotLines[i] {
			return fmt.Sprintf("line %d:\n  golden: %q\n  now:    %q", i+1, wantLines[i], gotLines[i])
		}
	}
	if len(gotLines) > len(wantLines) {
		return fmt.Sprintf("the run has %d extra line(s), starting at line %d: %q",
			len(gotLines)-len(wantLines), len(wantLines)+1, gotLines[len(wantLines)])
	}
	return "identical"
}

// memberOrder is the names of every member, in the order they joined.
func memberOrder(ids map[string]string) []string {
	names := make([]string, 0, len(ids))
	for name := range ids {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// nameFor is the member's name for an id.
func nameFor(ids map[string]string, id string) string {
	for name, memberID := range ids {
		if memberID == id {
			return name
		}
	}
	return ""
}
