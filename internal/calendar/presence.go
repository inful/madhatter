package calendar

import (
	"context"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math"
	"math/rand"
	"sort"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/dates"
)

// presenceMember is a member snapshot for template rendering. The fields
// exposed here are deliberately a small subset of the team-member row —
// enough to render a person's name and identifier without leaking
// sensitive internal state.
type presenceMember struct {
	ID    string
	Name  string
	Email string
}

// presenceSnapshot captures the per-day on-site/on-leave/WFH/HAT picture.
// It is built fresh per calendar request from the database, threaded
// through every event added on that day, and discarded when the day
// loop ends. There is no cross-request cache.
type presenceSnapshot struct {
	Date        string // "2006-01-02"
	IsWeekend   bool
	IsHoliday   bool
	HolidayName string

	TotalActive int
	OnSite      []presenceMember
	OnLeave     []presenceMember
	WFH         []presenceMember

	HATName     string
	HATIsCover  bool
	HATMemberID string

	// HATUncovered is true when the rota names a member who is on
	// leave and no cover was found: nobody is covering that day.
	// The rota keeps the assignment (the day is still owed), so the
	// absence of a cover row is the only signal — without this flag
	// the calendar would present the absent member as on duty.
	HATUncovered bool

	// ShuffledOrder is the deterministic per-day random order of present
	// members. Driven by the snapshot's ShuffleSeed so operators can
	// change the salt independently of the meetings agenda shuffle.
	ShuffledOrder []presenceMember
}

// HolidayLookup returns the holiday name for a date, or "" / false if
// the date is not a holiday. The web layer wires a holiday.Service
// adapter; tests can pass nil or a stub.
type HolidayLookup interface {
	GetHoliday(dateStr string) (name string, ok bool)
}

// noopHolidayLookup is the zero-value fallback used when no holiday
// service is wired in. Every date is non-holiday.
type noopHolidayLookup struct{}

func (noopHolidayLookup) GetHoliday(string) (string, bool) { return "", false }

// The window the presence preload covers: the rota keeps a rolling
// window, and the feed looks a year ahead.
const (
	presencePreloadDaysBehind = 400
	presencePreloadDaysAhead  = 400
)

// presenceBuilder builds a snapshot for a single date. It is reused
// across event adders on the same day inside the day loop.
//
// It reads and only reads. The calendar used to materialize the
// recurring WFH rows and run the seat-cap picker for every date in
// the feed's window before rendering it; the WFH scheduler owns both
// now, so a feed download cannot change what the rota looks like.
type presenceBuilder struct {
	db            *database.DB
	holidayLookup HolidayLookup
	shuffleSeed   string

	// active is the roster the request works from, read once. The
	// snapshot is built once per day of the feed's window — 90 days
	// for a member feed, the whole horizon for the team feed — and
	// every one of those days used to read the same team again. The
	// team does not change mid-request.
	active       []database.TeamMember
	activeLoaded bool

	// The leave and the WFH rows of the whole window, read once and
	// indexed by date. A feed download is a GET over ninety days, and
	// the builder used to ask the database for the day's leave and
	// the day's WFH rows again for every one of them: ~180 round
	// trips for one feed.
	leavesByDate map[string][]database.LeaveRecord
	wfhByDate    map[string][]database.WFHRequest
	preloaded    bool

	// The rota assignments of the whole window, read once and indexed
	// by date. The day's HAT comes from them, and they used to be read
	// one day at a time: a member feed over ninety days ran ninety
	// queries for the HAT alone.
	assignmentsByDate map[string][]database.RotaAssignment
	assignmentsLoaded bool
	assignmentsTried  bool
	assignmentsFrom   string
	assignmentsTo     string
}

func newPresenceBuilder(db *database.DB, h HolidayLookup, seed string) *presenceBuilder {
	if h == nil {
		h = noopHolidayLookup{}
	}
	if seed == "" {
		seed = "support-rota-presence"
	}
	return &presenceBuilder{
		db:                db,
		holidayLookup:     h,
		shuffleSeed:       seed,
		leavesByDate:      map[string][]database.LeaveRecord{},
		wfhByDate:         map[string][]database.WFHRequest{},
		assignmentsByDate: map[string][]database.RotaAssignment{},
	}
}

// Preload reads the leave and the WFH rows of a whole window, so the
// per-day snapshot does not ask for them again.
//
// The leave rows are indexed by every day they cover, not by their
// first day: a leave that runs over a week is on the rota for each of
// its days.
func (b *presenceBuilder) Preload(ctx context.Context, from, to string) error {
	leaves, err := b.db.GetLeaveRecordsInRange(ctx, from, to)
	if err != nil {
		return err
	}
	for i := range leaves {
		leave := &leaves[i]
		start := leave.StartDate.UTC().Truncate(dates.HoursPerDay * time.Hour)
		end := leave.EndDate.UTC().Truncate(dates.HoursPerDay * time.Hour)
		for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
			key := d.Format("2006-01-02")
			b.leavesByDate[key] = append(b.leavesByDate[key], *leave)
		}
	}

	wfhRequests, err := b.db.GetWFHRequestsByDateRange(ctx, from, to)
	if err != nil {
		return err
	}
	// Every row, not only the approved ones: the rule for who is at
	// home needs to see the rows that are NOT approved, because an
	// explicit decision (a withdrawal, a denial) is what tells it that
	// a member is coming in.
	for i := range wfhRequests {
		request := &wfhRequests[i]
		key, keyErr := time.Parse("2006-01-02", request.Date)
		if keyErr != nil {
			continue
		}
		dateStr := key.Format("2006-01-02")
		b.wfhByDate[dateStr] = append(b.wfhByDate[dateStr], *request)
	}

	b.preloaded = true
	return nil
}

// SnapshotFor computes the snapshot for dateStr without touching
// the database beyond reads. Idempotent and safe to call for
// past, today, and future dates.
//
// It is the only way to build a snapshot: a feed download is a GET,
// and the settlement hooks (recurring materializer, picker,
// co-presence writer) belong to the WFH scheduler, which runs them
// every 15 minutes.
func (b *presenceBuilder) SnapshotFor(ctx context.Context, dateStr string) (*presenceSnapshot, error) {
	date, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		return nil, fmt.Errorf("parse date %q: %w", dateStr, err)
	}

	active, leaveRecords, wfhRequests, err := b.loadActiveAndFlags(ctx, dateStr)
	if err != nil {
		return nil, err
	}

	onSite, onLeave, wfh := splitActiveByFlags(active, leaveRecords, wfhRequests, dateStr)

	hatName, hatID, hatIsCover, err := b.hatForDate(ctx, dateStr)
	if err != nil {
		return nil, fmt.Errorf("get HAT for date: %w", err)
	}

	holidayName, isHoliday := b.holidayLookup.GetHoliday(dateStr)
	shuffledMembers := b.shuffledMembersFor(active, dateStr)

	return b.assembleSnapshot(dateStr, date, active, onSite, onLeave, wfh, hatName, hatID, hatIsCover, holidayName, isHoliday, shuffledMembers), nil
}

// loadActiveAndFlags loads the active-member list, the leave records
// for the date, and the approved WFH requests for the date. Returned
// in one call so the error returns don't add branches to Build.
func (b *presenceBuilder) loadActiveAndFlags(ctx context.Context, dateStr string) ([]database.TeamMember, []database.LeaveRecord, []database.WFHRequest, error) {
	active, err := b.activeMembers(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	if !b.preloaded {
		// The window covers the rota's retention and the days the
		// feed looks ahead, so every day of it is in the preload.
		now := time.Now().UTC()
		from := now.AddDate(0, 0, -presencePreloadDaysBehind).Format("2006-01-02")
		to := now.AddDate(0, 0, presencePreloadDaysAhead).Format("2006-01-02")
		if preloadErr := b.Preload(ctx, from, to); preloadErr != nil {
			// The per-day queries still work: the preload is an
			// optimisation, not a requirement.
			slog.WarnContext(ctx, "calendar presence preload failed", "error", preloadErr)
		}
	}
	if b.preloaded {
		return active, b.leavesByDate[dateStr], b.wfhByDate[dateStr], nil
	}
	leaveRecords, err := b.db.GetLeaveByDate(ctx, dateStr)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("get leave by date: %w", err)
	}
	wfhRequests, err := b.db.GetWFHRequestsByDate(ctx, dateStr)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("get WFH requests by date: %w", err)
	}
	return active, leaveRecords, wfhRequests, nil
}

// activeMembers returns the active team members, reading them once
// per request and reusing them for every day of the feed's window.
// The team does not change while a feed is being built.
func (b *presenceBuilder) activeMembers(ctx context.Context) ([]database.TeamMember, error) {
	if b.activeLoaded {
		return b.active, nil
	}
	active, err := b.db.GetActiveTeamMembers(ctx)
	if err != nil {
		return nil, fmt.Errorf("get active team members: %w", err)
	}
	b.active = active
	b.activeLoaded = true
	return active, nil
}

// splitActiveByFlags partitions active members into on-site, on-leave,
// and WFH slices based on the leave and WFH flag records.
//
// Who is at home is the shared rule (database.AtHomeMemberIDs): an
// approved row, or a contractual recurring weekday — unless an explicit
// decision for that day says otherwise. The feed used to count only the
// rows that existed, so a member whose contracted day the materialiser
// had not reached yet was in the office in the feed and at home on the
// dashboard.
func splitActiveByFlags(active []database.TeamMember, leaveRecords []database.LeaveRecord, wfhRequests []database.WFHRequest, dateStr string) ([]presenceMember, []presenceMember, []presenceMember) {
	onLeaveSet := make(map[string]struct{}, len(leaveRecords))
	for i := range leaveRecords {
		onLeaveSet[leaveRecords[i].MemberID] = struct{}{}
	}
	wfhSet := database.AtHomeMemberIDs(active, dateStr, wfhRequests, onLeaveSet)

	onSite := make([]presenceMember, 0, len(active))
	onLeave := make([]presenceMember, 0, len(leaveRecords))
	wfh := make([]presenceMember, 0, len(wfhRequests))
	for i := range active {
		m := active[i]
		pm := presenceMember{ID: m.ID, Name: m.Name, Email: m.Email}
		switch {
		case isInSet(onLeaveSet, m.ID):
			onLeave = append(onLeave, pm)
		case isInSet(wfhSet, m.ID):
			wfh = append(wfh, pm)
		default:
			onSite = append(onSite, pm)
		}
	}
	sortByName(onSite)
	sortByName(onLeave)
	sortByName(wfh)
	return onSite, onLeave, wfh
}

// shuffledMembersFor returns the stable random order of active members
// for the given date, in presenceMember form.
func (b *presenceBuilder) shuffledMembersFor(active []database.TeamMember, dateStr string) []presenceMember {
	shuffled := stableShuffle(active, b.shuffleSeed+"|"+dateStr+"|presence")
	out := make([]presenceMember, 0, len(shuffled))
	for i := range shuffled {
		out = append(out, presenceMember{ID: shuffled[i].ID, Name: shuffled[i].Name, Email: shuffled[i].Email})
	}
	return out
}

// assembleSnapshot builds the final presenceSnapshot from the
// pre-computed pieces. Pure function.
func (b *presenceBuilder) assembleSnapshot(
	dateStr string,
	date time.Time,
	active []database.TeamMember,
	onSite, onLeave, wfh []presenceMember,
	hatName string,
	hatID string,
	hatIsCover bool,
	holidayName string,
	isHoliday bool,
	shuffledMembers []presenceMember,
) *presenceSnapshot {
	// The HAT is found by their id: the name is not a key, and two
	// members can carry the same one.
	hatMemberID := hatID
	// Nobody is covering when the rota names a member who is on
	// leave and no cover was found for the day. The HAT is the
	// original assignment in that case (a cover would have won the
	// lookup in getHATForDate).
	hatUncovered := false
	if hatMemberID != "" && !hatIsCover {
		for i := range onLeave {
			if onLeave[i].ID == hatMemberID {
				hatUncovered = true
				break
			}
		}
	}

	weekday := date.Weekday()
	return &presenceSnapshot{
		Date:          dateStr,
		IsWeekend:     weekday == time.Saturday || weekday == time.Sunday,
		IsHoliday:     isHoliday,
		HolidayName:   holidayName,
		TotalActive:   len(active),
		OnSite:        onSite,
		OnLeave:       onLeave,
		WFH:           wfh,
		HATName:       hatName,
		HATIsCover:    hatIsCover,
		HATMemberID:   hatMemberID,
		HATUncovered:  hatUncovered,
		ShuffledOrder: shuffledMembers,
	}
}

func isInSet(set map[string]struct{}, id string) bool {
	_, ok := set[id]
	return ok
}

func sortByName(members []presenceMember) {
	sort.Slice(members, func(i, j int) bool { return members[i].Name < members[j].Name })
}

// getHATForDate returns the day's HAT: the member's name, their id
// and whether a cover holds the day.
//
// The id comes with the name because a name is not a key: two
// members can carry the same display name, and the snapshot then
// resolved the day to whichever of them came first in the roster —
// the feed said the wrong person was on duty.
func getHATForDate(ctx context.Context, db *database.DB, dateStr string) (string, string, bool, error) {
	assignments, err := db.GetAssignmentsByDate(ctx, dateStr)
	if err != nil {
		return "", "", false, err
	}
	name, id, isCover := hatFromAssignments(assignments)
	return name, id, isCover, nil
}

// hatForDate returns the day's HAT from the window's assignments.
//
// The assignments of the whole window are read once and indexed by
// date, so the snapshot does not ask the database for the day's
// assignments again for every day of the feed's window: a member feed
// over ninety days ran ninety queries for the HAT alone.
//
// A day outside the preloaded window — or a preload that failed —
// falls back to the single-day query.
func (b *presenceBuilder) hatForDate(ctx context.Context, dateStr string) (string, string, bool, error) {
	if !b.assignmentsTried {
		b.assignmentsTried = true
		// The window the feed covers: the rota keeps a rolling window
		// and the feed looks a year ahead.
		now := time.Now().UTC()
		from := now.AddDate(0, 0, -presencePreloadDaysBehind).Format("2006-01-02")
		to := now.AddDate(0, 0, presencePreloadDaysAhead).Format("2006-01-02")
		assignments, err := b.db.GetAssignmentsByDateRange(ctx, from, to)
		if err != nil {
			// The per-day query still works: the preload is an
			// optimisation, not a requirement.
			slog.WarnContext(ctx, "calendar assignment preload failed", "error", err)
		} else {
			for i := range assignments {
				assignment := &assignments[i]
				b.assignmentsByDate[assignment.Date] = append(b.assignmentsByDate[assignment.Date], *assignment)
			}
			b.assignmentsLoaded = true
			b.assignmentsFrom = from
			b.assignmentsTo = to
		}
	}
	if b.assignmentsLoaded && dateStr >= b.assignmentsFrom && dateStr <= b.assignmentsTo {
		name, id, isCover := hatFromAssignments(b.assignmentsByDate[dateStr])
		return name, id, isCover, nil
	}
	return getHATForDate(ctx, b.db, dateStr)
}

// hatFromAssignments picks the day's HAT out of a day's assignments:
// the cover if there is one, the original otherwise. A day carries at
// most one of each (the schema's unique constraint on date and
// is_cover), so the choice is unambiguous.
func hatFromAssignments(assignments []database.RotaAssignment) (string, string, bool) {
	for i := range assignments {
		if assignments[i].IsCover {
			return assignments[i].MemberName, assignments[i].MemberID, true
		}
	}
	for i := range assignments {
		if !assignments[i].IsCover {
			return assignments[i].MemberName, assignments[i].MemberID, false
		}
	}
	return "", "", false
}

// stableShuffle returns a copy of members in a deterministic random
// order keyed by seedKey. Used for the snapshot's ShuffledOrder. Same
// algorithm as the meetings agenda shuffle, with a different seed.
func stableShuffle(members []database.TeamMember, seedKey string) []database.TeamMember {
	if len(members) <= 1 {
		return append([]database.TeamMember(nil), members...)
	}
	seed := stableSeed(seedKey)
	//nolint:gosec // Deterministic shuffle for template data; not used for security.
	rng := rand.New(rand.NewSource(int64(seed & math.MaxInt64)))
	out := append([]database.TeamMember(nil), members...)
	for i := len(out) - 1; i > 0; i-- {
		j := rng.Intn(i + 1)
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func stableSeed(key string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return h.Sum64()
}
