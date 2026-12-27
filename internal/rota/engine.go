package rota

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/dates"
	"github.com/inful/madhatter/internal/notify"
	sqlite3 "github.com/ncruces/go-sqlite3"
)

// HolidayChecker is a function that checks if a date should be skipped due to holidays.
type HolidayChecker func(date time.Time) bool

// MaxScheduleRangeDays bounds the range the schedule generator may be
// asked for.
//
// The engine writes one assignment per business day, so an unbounded
// range writes one row per day for the whole span: a start date that
// fails to parse used to become the zero time, and the engine walked
// ~740,000 days from year 1 and wrote ~480,000 assignment rows for
// dates in years 1-1970 — then reported success. "Regenerate" also
// deletes every assignment in the range first, so the request dies at
// the server's write timeout with the rota half rebuilt.
//
// Every surface that generates a schedule refuses a longer range: the
// web form, the CLI and the API. The value lives here so the three
// cannot drift.
const MaxScheduleRangeDays = 366

type Engine struct {
	db             *database.DB
	holidayChecker HolidayChecker
	notifier       notify.CoverSink

	// walkMu serializes the passes that keep an in-memory rotation
	// cursor (the batch pass and the reassign pass). Both cursors
	// live on the Engine, and the Engine is shared by every request,
	// so two passes running at once would interleave their cursor:
	// the cover split would then depend on which request won the
	// race rather than on the leave set.
	walkMu sync.Mutex

	// reassignWalk and batchWalk hold the in-memory rotation state of
	// the two passes that walk a set of leaves in a defined order.
	// Each pass owns its own cursor, so a deploy-time reassign and a
	// leave change never share one.
	//
	// The cursor is reset at the start of each pass and updated
	// after every cover assignment, so a multi-day leave walks
	// forward from the previous day's state without consulting the
	// DB (and therefore without walking backwards over a persisted
	// anchor that would produce wrong candidates).
	//
	// The ad-hoc AssignCoversForLeave path consults neither cursor:
	// it reads and writes the persisted state row.
	reassignWalk coverWalk
	batchWalk    coverWalk
}

// withDB returns an engine that reads and writes through another
// database handle.
//
// The copy is used for the operations that have to be atomic: the
// handle is bound to a transaction, so the whole run either lands or
// it does not. The holiday checker and the notifier are shared with
// the engine it came from.
//
// The in-memory walk cursors are not carried over: the regeneration
// does not use them (it goes through the persisted cover rotation
// state, which the transaction carries with it), and a copy of the
// engine's lock would be a copy of a lock.
func (e *Engine) withDB(db *database.DB) *Engine {
	return &Engine{
		db:             db,
		holidayChecker: e.holidayChecker,
		notifier:       e.notifier,
	}
}

// isUniqueViolation reports whether the error is SQLite refusing a
// duplicate row. The rota holds one original and one cover per day, so
// two schedulers writing the same day collide — and the day is
// already assigned, which is the outcome we want.
func isUniqueViolation(err error) bool {
	if sqliteErr, ok := errors.AsType[*sqlite3.Error](err); ok {
		return sqliteErr.ExtendedCode() == sqlite3.CONSTRAINT_UNIQUE
	}
	return false
}

// coverWalk is the in-memory cursor of a rotation pass: the slot of
// the member who covered the last cover day of the pass, the member
// themselves, and the date of that day. The candidate for the next
// cover day is the member after that one — the rotation advances one
// member per cover.
//
// The member is the anchor, not the slot: the member list is
// alphabetical, so a roster change shifts every slot, and a slot
// anchor hands the day after a colleague joins back to the person who
// was on duty the day before. The slot is the fallback for an anchor
// member who has left the team.
type coverWalk struct {
	lastDate     time.Time
	lastIndex    int
	lastMemberID string
}

// reset returns the cursor to its starting point, so the next pass
// starts from the first member of the list.
func (w *coverWalk) reset() {
	w.lastDate = time.Time{}
	w.lastIndex = 0
	w.lastMemberID = ""
}

// indexFor returns the candidate slot for a cover day: the member
// after the one who covered the last cover of the pass.
//
// The candidate does not depend on the order the days are walked in.
// The rotation advances one member per cover — the rule the persisted
// anchor follows — so a leave that is walked after a longer one takes
// the next member of the rotation, not the member before the last
// cover. The date delta this replaced turned the covers of an
// overlapping leave into a walk backwards: the member who had already
// covered came back for a second day, and the batch and the ad-hoc
// path ended up describing different rotations for the same day.
func (w *coverWalk) indexFor(members []database.TeamMember) int {
	teamSize := len(members)
	if teamSize <= 0 {
		return 0
	}
	if w.lastDate.IsZero() {
		// First cover day of the pass: seed at index 0.
		return 0
	}
	anchor := -1
	if w.lastMemberID != "" {
		anchor = memberSlot(members, w.lastMemberID)
	}
	return anchorIndex(anchor, w.lastIndex, 1, teamSize)
}

// commit records the slot and the member who covered a day.
//
// The rotation advances one member per cover, and every cover counts:
// a leave whose cover days are older than the days already walked is
// still a leave, and its cover days must land on different colleagues.
//
// The cursor used to refuse to move backwards over those older days.
// It kept the member it already stood on, so every cover day of the
// overlapping leave got the same colleague — one person covered the
// whole absence. Before that, the cursor walked backwards instead,
// which spread the covers but left the cursor and the persisted
// anchor describing different rotations.
func (w *coverWalk) commit(d time.Time, index int, memberID string) {
	w.lastDate = d.UTC().Truncate(dates.HoursPerDay * time.Hour)
	w.lastIndex = index
	w.lastMemberID = memberID
}

// The engine fires the production cover event: notify.CoverEvent
// carries the fields, notify.CoverSink is the one method it needs.
// nil disables notifications; tests can omit the dependency.
//
// The event used to be mirrored here — a field-for-field copy of
// notify.CoverEvent — and translated by an adapter, because the
// engine was thought to sit below the notify package. It does not:
// notify does not depend on the rota, so the mirror bought nothing
// but a second copy of every field the event grows.

var errMemberNotScheduled = errors.New("member not scheduled for this date")

func NewEngine(db *database.DB) *Engine {
	return &Engine{
		db:             db,
		holidayChecker: nil,
	}
}

// SetHolidayChecker sets a function that checks if dates are holidays.
func (e *Engine) SetHolidayChecker(checker HolidayChecker) {
	e.holidayChecker = checker
}

// SetNotifier wires a notifier that the engine calls after assigning
// covers. nil disables notifications; tests can omit the dependency.
func (e *Engine) SetNotifier(n notify.CoverSink) {
	e.notifier = n
}

// GenerateSchedule creates round-robin assignments for a date range.
func (e *Engine) GenerateSchedule(ctx context.Context, startDate, endDate time.Time) error {
	members, err := e.db.GetActiveTeamMembers(ctx)
	if err != nil {
		return err
	}

	if len(members) == 0 {
		return errors.New("no active team members")
	}

	currentDate := startDate

	for currentDate.Before(endDate.AddDate(0, 0, 1)) {
		if err := e.processDate(ctx, currentDate, members); err != nil {
			return err
		}
		currentDate = currentDate.AddDate(0, 0, 1)
	}

	return nil
}

// processDate handles assignment for a single date. The R1 (original)
// member is read from the persisted R1 rotation state, not from an
// in-memory cursor — this is what lets schedule generation be split
// across multiple calls (EnsureSchedule, GenerateMissingDays,
// RegenerateSchedule) without losing the cursor's place.
//
// On a successful original-assignment write the R1 state is advanced
// to (currentDate, usedIndex), so the next business day's index
// will be one slot further. The advance is keyed off the actual
// write, not off processDate's call, which is the rule "R1 only
// advances when a new original assignment is written".
func (e *Engine) processDate(ctx context.Context, currentDate time.Time, members []database.TeamMember) error {
	// Skip weekends
	if dates.IsWeekend(currentDate) {
		return nil
	}

	// Skip holidays if holiday checker is configured
	if e.holidayChecker != nil && e.holidayChecker(currentDate) {
		return nil
	}

	dateStr := currentDate.Format("2006-01-02")
	leaves, err := e.db.GetLeaveByDate(ctx, dateStr)
	if err != nil {
		return err
	}

	r1Index, err := e.r1RotationIndex(ctx, currentDate, members)
	if err != nil {
		return err
	}
	originalMember := members[r1Index]
	coveringMember, err := e.determineCoveringMember(ctx, originalMember, leaves, members, currentDate)
	if err != nil {
		return err
	}

	if err := e.createAssignment(ctx, currentDate, dateStr, r1Index, originalMember, coveringMember); err != nil {
		return err
	}

	return nil
}

// determineCoveringMember finds who should cover the assignment.
// Uses independent R2 cover rotation for fair distribution.
//
// If the cover rotation state cannot be read (a real DB error, not
// the sql.ErrNoRows "no state yet" case which the state reader
// handles internally), the error is returned to the caller. The
// caller (processDate) then fails the whole schedule generation
// rather than silently producing a schedule where the on-leave
// member "covers" themselves.
func (e *Engine) determineCoveringMember(ctx context.Context, originalMember database.TeamMember, leaves []database.LeaveRecord, members []database.TeamMember, currentDate time.Time) (database.TeamMember, error) {
	if !originalIsOnLeave(originalMember, leaves) {
		return originalMember, nil
	}

	// Two-phase: compute the candidate slot, let findCover
	// resolve the actual cover (which may differ if the
	// candidate is on leave), then commit the actual-cover
	// slot. This is what keeps two consecutive covers from
	// landing on the same person when the candidate is on
	// leave — the state records the slot of the person who
	// actually covered, so the next call advances from there.
	candidate, err := e.computeCoverRotationIndex(ctx, currentDate, members)
	if err != nil {
		return database.TeamMember{}, err
	}

	// The people who are on duty on the days either side of this
	// one. A cover must not land next to somebody's own day: they
	// would be on duty two days running.
	busyBefore, busyAfter, err := e.onDutyAround(ctx, currentDate, members)
	if err != nil {
		return database.TeamMember{}, err
	}

	cover, coverErr := e.findCover(members, leaves, candidate, busyBefore, busyAfter)
	if coverErr != nil {
		// No available cover (e.g. every other member is on leave)
		// falls through to the original member: the original
		// assignment remains in place, and the schedule still
		// surfaces a clear "this person was supposed to be on rota
		// but no one could cover" state. This is the historical
		// behavior and is intentional, not an error.
		return originalMember, nil //nolint:nilerr // no cover available falls through to the original member
	}
	e.recordActualCoverSlotFor(ctx, currentDate, members, cover.ID, sourceAdHoc)
	return cover, nil
}

// originalIsOnLeave returns true if memberID appears in leaves
// for the current day. Extracted to keep determineCoveringMember
// readable — the for/if nesting was a nestif warning.
func originalIsOnLeave(member database.TeamMember, leaves []database.LeaveRecord) bool {
	for i := range leaves {
		if leaves[i].MemberID == member.ID {
			return true
		}
	}
	return false
}

// createAssignment writes the rota assignment for one date and, on a
// successful original-assignment insert, advances the R1 rotation
// state to (currentDate, r1Index). The advance is the "only when a
// new original assignment is written" rule: a failed write leaves
// the state untouched so a retry can pick up at the same index.
//
// currentDate is the time.Time the engine was processing (used to
// stamp the new R1 state); dateStr is the same date formatted for
// the assignment row. r1Index is the member slot the caller chose
// from the persisted R1 state — it is what we record as the index
// for this date in the new state row.
func (e *Engine) createAssignment(
	ctx context.Context,
	currentDate time.Time,
	dateStr string,
	r1Index int,
	originalMember, coveringMember database.TeamMember,
) error {
	if coveringMember.ID != originalMember.ID {
		return e.createCoveredDay(ctx, currentDate, dateStr, r1Index, originalMember, coveringMember)
	}

	// For non-cover assignments, just create the original.
	if _, err := e.db.CreateRotaAssignment(ctx, dateStr, coveringMember.ID, false, nil); err != nil {
		if isUniqueViolation(err) {
			// Another scheduler filled this day first; its row stands.
			return nil
		}
		return err
	}
	return e.advanceR1RotationState(ctx, currentDate, r1Index, originalMember.ID)
}

// createCoveredDay writes the day a member on leave is covered:
// the original assignment for the person away, and the cover row that
// points at it.
func (e *Engine) createCoveredDay(
	ctx context.Context,
	currentDate time.Time,
	dateStr string,
	r1Index int,
	originalMember, coveringMember database.TeamMember,
) error {
	originalAssignmentID, err := e.db.CreateRotaAssignment(ctx, dateStr, originalMember.ID, false, nil)
	if err != nil {
		if isUniqueViolation(err) {
			// Another scheduler filled this day first. Its row
			// stands — the day is on the rota, which is the
			// outcome we want — and this scheduler leaves it
			// alone rather than failing the request.
			return nil
		}
		return err
	}
	// The original is on disk; advance R1 before the cover
	// write. If the cover write fails the next HandleLeaveChange
	// pass will re-create it, and the R1 state is already
	// correct (the original was written, so advancing was
	// correct).
	if advanceErr := e.advanceR1RotationState(ctx, currentDate, r1Index, originalMember.ID); advanceErr != nil {
		return advanceErr
	}

	// Create the cover assignment
	_, err = e.db.CreateRotaAssignment(ctx, dateStr, coveringMember.ID, true, &originalAssignmentID)
	if err != nil && isUniqueViolation(err) {
		// Another writer put a cover on this day first. Theirs
		// stands; the cover pass will reconcile it.
		return nil
	}
	return err
}

// advanceR1RotationState persists the R1 (last_date, last_index)
// pair. Truncates currentDate to midnight UTC so equality checks
// against the stored state work in the same coordinate space as
// the R2 rotation.
//
// The anchor is the last day written, in date order, and it only
// moves forward. A day filled in afterwards — a gap in the middle of
// the schedule, left by a member who was deleted — is older than the
// anchor: moving the anchor back to it would make every later day
// derive from the gap instead of from the day that was really last.
//
// The rule is in the statement, not in a read followed by a write:
// two requests that both generate a day could both read the old
// anchor, both pass a "do not move backwards" check, and the later
// write win — leaving the anchor on an earlier day than the one that
// was really written last, so every day after it derived from the
// wrong day. One statement cannot interleave with itself.
func (e *Engine) advanceR1RotationState(ctx context.Context, currentDate time.Time, index int, memberID string) error {
	truncated := currentDate.UTC().Truncate(dates.HoursPerDay * time.Hour)
	return e.db.AdvanceR1RotationState(ctx, truncated, index, memberID)
}

// findCover returns members[startIndex] if they are not on leave, or the
// next available member cyclically after them. The new cover rotation
// index points directly at the person who should cover, so the search
// starts at startIndex (not startIndex+1) — the old "start after the R1"
// behavior is no longer needed because the rotation index is independent
// of who's on leave as the R1.
//
// The people who are on duty on the days either side are skipped
// first: a cover next to somebody's own day means two days on duty
// running. When every member who is not on leave is already on duty
// next door, the search falls back to the least bad of them: a member
// who is on duty tomorrow is worse than one who was on duty
// yesterday, because the streak is still ahead of them. A run of two
// days is better than nobody covering at all.
func (e *Engine) findCover(members []database.TeamMember, leaves []database.LeaveRecord, startIndex int, busyBefore, busyAfter map[string]struct{}) (database.TeamMember, error) {
	best := database.TeamMember{}
	bestRank := 4
	for i := range members {
		candidateIndex := (startIndex + i) % len(members)
		candidate := members[candidateIndex]

		if memberOnLeave(candidate, leaves) {
			continue
		}

		// Rank the candidate by how close the cover lands to their own
		// days: 0 is free on both sides, 3 is on duty on both.
		rank := 0
		if _, busy := busyAfter[candidate.ID]; busy {
			rank += 2
		}
		if _, busy := busyBefore[candidate.ID]; busy {
			rank++
		}
		if rank == 0 {
			return candidate, nil
		}
		if rank < bestRank {
			best, bestRank = candidate, rank
		}
	}

	if best.ID != "" {
		return best, nil
	}

	return database.TeamMember{}, errNoCoverAvailable
}

// errNoCoverAvailable is returned when no member can take the cover.
//
// It is not a failure: the day simply has no cover, and the rota
// carries on.
var errNoCoverAvailable = errors.New("no available cover found")

// leaveCoverCandidate works out who covers the day: the rotation
// slot, the people on duty around it, and the member who can serve.
//
// The no-cover outcome is a sentinel of its own so the caller can
// tell it apart from a failure.
func (e *Engine) leaveCoverCandidate(ctx context.Context, d time.Time, members []database.TeamMember, allLeaves []database.LeaveRecord, src rotationSource) (database.TeamMember, error) {
	candidate, err := e.computeRotationIndex(ctx, d, members, src)
	if err != nil {
		return database.TeamMember{}, err
	}

	// The people who are on duty on the days either side of this
	// one: a cover next to somebody's own day is two days on duty
	// running.
	busyBefore, busyAfter, err := e.onDutyAround(ctx, d, members)
	if err != nil {
		return database.TeamMember{}, err
	}

	cover, err := e.findCover(members, allLeaves, candidate, busyBefore, busyAfter)
	if err != nil {
		return database.TeamMember{}, errNoCoverAvailable
	}
	return cover, nil
}

// memberOnLeave reports whether the member has a leave row that day.
func memberOnLeave(member database.TeamMember, leaves []database.LeaveRecord) bool {
	for j := range leaves {
		if leaves[j].MemberID == member.ID {
			return true
		}
	}
	return false
}

// onDutyAround is the set of members who are on duty on the day
// before or the day after the given date.
//
// The day before is read from the assignments. The day after is the
// member the rota will pick — the rota is generated a day at a time,
// so tomorrow's cover is not known yet, and the rostered member is
// the closest thing to it.
func (e *Engine) onDutyAround(ctx context.Context, d time.Time, members []database.TeamMember) (map[string]struct{}, map[string]struct{}, error) {
	before := map[string]struct{}{}
	after := map[string]struct{}{}
	if err := e.markOnDutyBefore(ctx, d, before); err != nil {
		return nil, nil, err
	}
	if err := e.markOnDutyAfter(ctx, d, members, after); err != nil {
		return nil, nil, err
	}
	return before, after, nil
}

// markOnDutyBefore marks whoever was on duty the day before.
func (e *Engine) markOnDutyBefore(ctx context.Context, d time.Time, busy map[string]struct{}) error {
	previous := d.AddDate(0, 0, -1)
	for e.shouldSkipDate(previous) {
		previous = previous.AddDate(0, 0, -1)
	}
	assignments, err := e.db.GetAssignmentsByDate(ctx, previous.Format("2006-01-02"))
	if err != nil {
		return err
	}
	for i := range assignments {
		busy[assignments[i].MemberID] = struct{}{}
	}
	return nil
}

// markOnDutyAfter marks whoever the rota will pick the day after. The
// rota is generated ahead of time, so the assignment usually exists;
// when it does not, the rotation says who it will be.
//
// The cover rows count, exactly as they do on the day before: a cover
// is a duty day, and the rule the two sides implement is "no two duty
// days in a row". Only one of them counted them, so a colleague who
// merely covered yesterday was penalized as if it were their own day
// while a colleague who would cover tomorrow was not penalized at
// all — and the cover choice was asymmetric around the day being
// staffed.
func (e *Engine) markOnDutyAfter(ctx context.Context, d time.Time, members []database.TeamMember, busy map[string]struct{}) error {
	next := d.AddDate(0, 0, 1)
	for e.shouldSkipDate(next) {
		next = next.AddDate(0, 0, 1)
	}
	nextAssignments, err := e.db.GetAssignmentsByDate(ctx, next.Format("2006-01-02"))
	if err != nil {
		return err
	}
	if len(nextAssignments) > 0 {
		for i := range nextAssignments {
			busy[nextAssignments[i].MemberID] = struct{}{}
		}
		return nil
	}

	index, err := e.r1RotationIndex(ctx, next, members)
	if err != nil {
		return err
	}
	if index >= 0 && index < len(members) {
		busy[members[index].ID] = struct{}{}
	}
	return nil
}

// AssignCoversForLeave creates cover assignments for a leave record.
// Reads and writes the ad-hoc rotation state. ReassignCovers uses
// AssignCoversForLeaveWithReassignAnchor instead so its writes don't
// disturb the state that single-call AssignCoversForLeave reads.
func (e *Engine) AssignCoversForLeave(ctx context.Context, leaveID string) error {
	err := e.assignCoversForLeave(ctx, leaveID, sourceAdHoc)
	return err
}

// AssignCoversForLeaveWithReassignAnchor is the ReassignCovers-side
// twin of AssignCoversForLeave. The cover assignment is identical,
// but the rotation anchor read/written is the reassign one — so a
// reassign run never disturbs the state that subsequent
// AssignCoversForLeave calls (web form, API, manual reprocess) read.
// Both paths write to the same cover rows; only the rotation state
// row differs.
func (e *Engine) AssignCoversForLeaveWithReassignAnchor(ctx context.Context, leaveID string) error {
	err := e.assignCoversForLeave(ctx, leaveID, sourceReassign)
	return err
}

// AssignCoversForActiveLeaves recomputes the cover assignments for
// every active leave, walking the leaves in a defined order — start
// date, then member ID — from a clean rotation cursor.
//
// The cover rotation is a sequence: the candidate for a cover day is
// the member after the one who covered the previous cover day. With
// a single shared counter, the split of the cover work depends on
// the order the leave requests happened to be processed in: two
// colleagues could end up with very different shares of the same
// absence, decided by which request was approved first. Walking the
// whole active set in a fixed order makes the result a function of
// the rota — the active leaves and the team — instead.
//
// The pass is idempotent: running it twice leaves the same covers.
func (e *Engine) AssignCoversForActiveLeaves(ctx context.Context) error {
	// The pass keeps its rotation cursor on the Engine, and the
	// Engine is shared by every request: two passes at once would
	// interleave one cursor and the cover split would depend on
	// which request won the race.
	e.walkMu.Lock()
	defer e.walkMu.Unlock()

	leaves, err := e.db.GetLeaveRecords(ctx)
	if err != nil {
		return fmt.Errorf("list leaves: %w", err)
	}

	active := activeLeavesInOrder(leaves)

	// The covers as they are now, so the pass can tell which leaves
	// changed and only those notify anybody. One query over the span
	// of all the leaves, not two per leave.
	activeRecords := make([]database.LeaveRecord, 0, len(active))
	for _, l := range active {
		activeRecords = append(activeRecords, *l)
	}
	before, snapshotErr := snapshotCoversForLeaves(ctx, e.db, activeRecords)
	if snapshotErr != nil {
		return snapshotErr
	}

	members, err := e.db.GetActiveTeamMembers(ctx)
	if err != nil {
		return err
	}

	// The walk starts from a clean cursor: the result must not depend
	// on what an earlier pass left behind.
	e.batchWalk.reset()
	defer e.batchWalk.reset()

	for _, l := range active {
		if err := e.assignCoversForLeave(ctx, l.ID, sourceBatch); err != nil {
			return err
		}
	}

	// The covers after the pass, for every leave at once. A cover can
	// be moved by a LATER leave's walk, so the per-leave result the
	// walk returned does not show it — one query over the span of all
	// the leaves, not one per leave.
	after, snapshotErr := snapshotCoversForLeaves(ctx, e.db, activeRecords)
	if snapshotErr != nil {
		return snapshotErr
	}

	e.notifyCoverChanges(ctx, active, before, after, members)
	return nil
}

// activeLeavesInOrder returns the leaves the rota still covers, in the
// order the pass walks them: start date, then member ID.
//
// The member breaks the tie so the order does not depend on the order
// the requests arrived in (the leave ID would do too, but the member
// is what the split is about).
func activeLeavesInOrder(leaves []database.LeaveRecord) []*database.LeaveRecord {
	active := make([]*database.LeaveRecord, 0, len(leaves))
	for i := range leaves {
		if IsLeaveActive(leaves[i].Status) {
			active = append(active, &leaves[i])
		}
	}
	sort.Slice(active, func(i, j int) bool {
		if !active[i].StartDate.Equal(active[j].StartDate) {
			return active[i].StartDate.Before(active[j].StartDate)
		}
		return active[i].MemberID < active[j].MemberID
	})
	return active
}

// notifyCoverChanges tells the members whose cover changed.
func (e *Engine) notifyCoverChanges(ctx context.Context, active []*database.LeaveRecord, before, after map[string]map[string]string, members []database.TeamMember) {
	// A cover on a day two leaves share is in both leaves' maps, so
	// the same member would be told twice about the same day. The
	// notified days are remembered, and each one is told once.
	notified := map[string]struct{}{}
	for _, l := range active {
		notifyCoverChangesForLeave(ctx, e, l, members, before[l.ID], after[l.ID], notified)
	}
}

// notifyCoverChangesForLeave tells the members whose cover changed in
// one leave.
//
// The notified days are the ones already told about: a day two
// leaves share is in both leaves' diffs, and the colleague must hear
// about it once. The set is shared across the leaves of a pass.
//
// Both passes that report a changed cover go through here — the batch
// pass that assigns the covers, and the reassign pass that runs on
// every deploy. The rule used to live in the batch pass only, so the
// reassign pass told a colleague twice about a shared day.
func notifyCoverChangesForLeave(ctx context.Context, e *Engine, l *database.LeaveRecord, members []database.TeamMember, before, after map[string]string, notified map[string]struct{}) {
	gained, lost := coverChanges(before, after)
	for memberID, dates := range gained {
		dates = unseenDays(notified, memberID, dates)
		if len(dates) == 0 {
			continue
		}
		e.fireCover(ctx, l, members, map[string][]string{memberID: dates}, "")
	}
	for memberID, dates := range lost {
		if _, still := gained[memberID]; still {
			// Still on the rota for this leave: the ordinary
			// "you are covering" event covers them.
			continue
		}
		dates = unseenDays(notified, memberID, dates)
		if len(dates) == 0 {
			continue
		}
		e.fireCoverMoved(ctx, l, members, memberID, dates)
	}
}

// notifyCoverChanges tells the members whose cover changed.
//
// The member who GAINS a day and the member who LOSES one are both
// told: the pass used to notify only the one who gained it, so a
// colleague whose duty moved was never told, and their own calendar
// still showed them on duty.
// unseenDays drops the days already told about for a member and
// remembers the rest.
func unseenDays(notified map[string]struct{}, memberID string, dates []string) []string {
	out := make([]string, 0, len(dates))
	for _, date := range dates {
		key := memberID + "\x00" + date
		if _, ok := notified[key]; ok {
			continue
		}
		notified[key] = struct{}{}
		out = append(out, date)
	}
	return out
}

// coverChanges returns the members who gained a cover day and the
// members who lost one, with the days each of them had.
func coverChanges(before, after map[string]string) (gained, lost map[string][]string) {
	gained = make(map[string][]string)
	lost = make(map[string][]string)
	for date, memberID := range after {
		if before[date] != memberID {
			gained[memberID] = append(gained[memberID], date)
		}
	}
	for date, memberID := range before {
		if after[date] != memberID {
			lost[memberID] = append(lost[memberID], date)
		}
	}
	for _, dates := range gained {
		sort.Strings(dates)
	}
	for _, dates := range lost {
		sort.Strings(dates)
	}
	return gained, lost
}

// computeBatchRotationIndex returns the candidate slot for a cover
// day in the batch pass. It reads the pass's in-memory cursor, not
// the persisted state row, so the pass is a pure function of the
// leave set and the team.
//
// The day is not consulted: the candidate is the member after the one
// who covered last in the pass, whatever the order the days were
// walked in. The cursor is the pass's own sequence; the persisted
// anchor is what the next cover outside the pass continues from, and
// it holds the NEWEST cover — so the two are not the same thing.
func (e *Engine) computeBatchRotationIndex(_ context.Context, _ time.Time, members []database.TeamMember) (int, error) {
	if len(members) == 0 {
		return 0, nil
	}
	return e.batchWalk.indexFor(members), nil
}

// commitBatchRotationState records the member who covered a day in
// the batch pass's cursor, and writes the persisted state row the
// schedule generator reads.
//
// The persisted row keeps the newest cover: it refuses to move
// backwards, so a pass over the older absences leaves the anchor
// where the newest cover left it.
func (e *Engine) commitBatchRotationState(ctx context.Context, currentDate time.Time, index int, memberID string) error {
	truncated := currentDate.UTC().Truncate(dates.HoursPerDay * time.Hour)
	e.batchWalk.commit(truncated, index, memberID)
	return e.commitCoverRotationState(ctx, currentDate, index, memberID)
}

// assignCoversForLeave is the shared implementation. src picks which
// rotation anchor to read and write.
func (e *Engine) assignCoversForLeave(ctx context.Context, leaveID string, src rotationSource) error {
	leave, err := e.db.GetLeaveByID(ctx, leaveID)
	if err != nil {
		return err
	}

	// If leave is not active, nothing to do (reconciliation handles cleanup)
	if !IsLeaveActive(leave.Status) {
		return nil
	}

	members, err := e.db.GetActiveTeamMembers(ctx)
	if err != nil {
		return err
	}

	coverDates, err := e.processLeaveDates(ctx, leave, members, leaveID, src)
	if err != nil {
		return err
	}

	// Only the ad-hoc path fires CoverAssigned events. The reassign
	// path may re-process leaves that already fired events on their
	// first processing; firing again would duplicate notifications.
	// The batch path fires its own events, once the pass is done and
	// it knows which covers actually changed.
	if src == sourceAdHoc {
		e.fireCoverAssigned(ctx, leave, members, coverDates)
	}
	return nil
}

// fireCoverAssigned emits one CoverAssigned event per cover member,
// with the date range they were assigned. The notifier itself
// resolves the email address; the engine only knows the member_id
// and the dates.
func (e *Engine) fireCoverAssigned(ctx context.Context, leave *database.LeaveRecord, members []database.TeamMember, coverDates map[string][]string) {
	e.fireCover(ctx, leave, members, coverDates, "")
}

// fireCoverMoved tells a colleague that their cover moved to somebody
// else.
func (e *Engine) fireCoverMoved(ctx context.Context, leave *database.LeaveRecord, members []database.TeamMember, coverMemberID string, dates []string) {
	if len(dates) == 0 {
		return
	}
	e.fireCover(ctx, leave, members, map[string][]string{coverMemberID: dates}, "cover_moved")
}

// fireCover sends the cover notification for one member.
func (e *Engine) fireCover(ctx context.Context, leave *database.LeaveRecord, members []database.TeamMember, coverDates map[string][]string, resolvedBy string) {
	if e.notifier == nil || len(coverDates) == 0 {
		return
	}
	leaveName := memberNameByID(members, leave.MemberID)
	for coverID, dates := range coverDates {
		if len(dates) == 0 {
			continue
		}
		e.notifier.CoverAssigned(ctx, notify.CoverEvent{
			LeaveID:         leave.ID,
			LeaveMemberID:   leave.MemberID,
			LeaveMemberName: leaveName,
			CoverMemberID:   coverID,
			CoverMemberName: memberNameByID(members, coverID),
			StartDate:       dates[0],
			EndDate:         dates[len(dates)-1],
			ResolvedBy:      resolvedBy,
		})
	}
}

// memberNameByID looks up a member name in a slice. Returns "" if
// not found. Used to build the cover event payloads without a DB lookup.
func memberNameByID(members []database.TeamMember, id string) string {
	for i := range members {
		if members[i].ID == id {
			return members[i].Name
		}
	}
	return ""
}

// getNextCoverIndex was removed when the cover rotation was switched
// to a date-derivable index (see coverRotationIndex). The old
// DB-anchored rotation was the source of the "same person always
// covers" bug: in DESC processing order, the only covers on the rota
// have date >= referenceDate, so getNextCoverIndex always fell
// through to "no prior cover" and findCover always returned
// members[0].

// processLeaveDates processes each day of leave and creates cover
// assignments. It returns a map from cover member_id to the list of
// dates (ascending) on which that member was assigned cover. Skipped
// dates (weekends, holidays, days with no cover available) are
// omitted. The caller uses the map to fire one CoverAssigned event
// per cover member with their full date range.
//
// The cover rotation index for each day is computed from the date
// alone (see coverRotationIndex), so there's no cross-day index to
// track — the old startIndex parameter is gone. src selects which
// rotation anchor to use for the compute/commit pair.
func (e *Engine) processLeaveDates(ctx context.Context, leave *database.LeaveRecord, members []database.TeamMember, leaveID string, src rotationSource) (map[string][]string, error) {
	coverDates := make(map[string][]string)

	// The walk stops at the last day the rota has an assignment for.
	// A day after it cannot have the leaver's own assignment, so it
	// cannot have a cover either — and the walk used to ask the
	// database for every day of the leave: a three-month leave is
	// sixty-five queries of nothing on every later leave report.
	end := leave.EndDate
	last, err := e.db.GetLatestAssignmentDate(ctx)
	if err != nil {
		return nil, err
	}
	if last != "" {
		if lastDay, parseErr := time.Parse("2006-01-02", last); parseErr == nil && lastDay.Before(end) {
			end = lastDay
		}
	}

	for d := leave.StartDate; d.Before(end.AddDate(0, 0, 1)); d = d.AddDate(0, 0, 1) {
		coverID, err := e.processLeaveDate(ctx, d, members, leave, leaveID, src)
		if err != nil {
			return nil, err
		}
		if coverID != "" {
			dateStr := d.Format("2006-01-02")
			coverDates[coverID] = append(coverDates[coverID], dateStr)
		}
	}
	return coverDates, nil
}

// shouldSkipDate checks if a date should be skipped (weekend or holiday).
func (e *Engine) shouldSkipDate(d time.Time) bool {
	// Skip weekends
	if dates.IsWeekend(d) {
		return true
	}

	// Skip holidays if holiday checker is configured
	if e.holidayChecker != nil && e.holidayChecker(d) {
		return true
	}

	return false
}

// computeCoverRotationIndex returns the cover rotation candidate
// index for currentDate. It is a pure read: no state is written.
// The caller is expected to pick the cover via findCover and then
// call commitCoverRotationState with the slot of the cover that
// was actually assigned — which may differ from the candidate if
// the candidate was on leave and findCover fell through to the
// next non-on-leave member.
//
// The state shape: a (last_date, last_index, last_member_id) triple.
// The rotation follows the member: the member list is alphabetical,
// so a colleague joining shifts every slot, and a slot anchor hands
// the day after the join back to the person who was on duty the day
// before. The stored slot is the fallback for an anchor member who
// has left the team.
//
// For any later date, the candidate is the member after the anchor,
// modulo teamSize: the rotation advances one member per cover,
// because the state moves once per cover.
//
// The engine only ever queries for dates >= state.last_date, so
// the state always moves forward in time. On the first call
// after a fresh database, no row exists yet and the function
// returns 0 without writing. The caller's subsequent
// commitCoverRotationState call seeds the row with the slot of
// the person who actually covered currentDate — which is
// usually 0 too, but can be > 0 if the person at index 0 is on
// leave and findCover walked past them.
//
// If a caller ever queries for a date before the stored state
// (which should not happen — the engine only looks forward), we
// walk backward from the stored state without updating it. This
// is a safety net, not a normal code path.
func (e *Engine) computeCoverRotationIndex(ctx context.Context, currentDate time.Time, members []database.TeamMember) (int, error) {
	teamSize := len(members)
	if teamSize <= 0 {
		return 0, nil
	}
	currentDate = currentDate.UTC().Truncate(dates.HoursPerDay * time.Hour)

	lastDate, lastIndex, lastMemberID, err := e.db.GetCoverRotationState(ctx)
	if err != nil {
		// sql.ErrNoRows means no state yet. The caller will commit
		// the actual-cover slot on the first successful call, so
		// we just return the default seed value of 0 without
		// touching the DB. Any other error is a real failure.
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, fmt.Errorf("read cover rotation state: %w", err)
	}

	lastDate = lastDate.UTC().Truncate(dates.HoursPerDay * time.Hour)

	// The anchor: the member who covered last. The rotation follows
	// the member, not the slot number — the member list is
	// alphabetical, so a roster change shifts what every slot
	// means. The stored slot is the fallback for an anchor member
	// who has left the team.
	anchor := -1
	if lastMemberID != "" {
		anchor = memberSlot(members, lastMemberID)
	}

	switch {
	case currentDate.Equal(lastDate):
		// Same date as the last computed index — return it directly.
		// modNonNegative (not the built-in %) so a corrupt
		// negative lastIndex in the DB can't produce a negative
		// candidate index for findCover.
		return anchorIndex(anchor, lastIndex, 0, teamSize), nil

	case currentDate.After(lastDate):
		// Advance one member per cover.
		//
		// The state moves once per cover — it holds the member who
		// actually covered — so the next candidate is the person
		// after them. Counting *working days* between the
		// covers instead froze the rotation: with a team of N and
		// covers N working days apart, the candidate advanced by N,
		// which is N mod N, and the same colleague covered every day
		// of a long leave. One member per cover keeps the covers
		// spread across the team, which is what the rotation is for.
		//
		// No state write here — the caller commits the actual-cover
		// member, not this candidate.
		return anchorIndex(anchor, lastIndex, 1, teamSize), nil

	default:
		// currentDate is before the stored state. The engine only
		// looks forward, so this should not happen in normal
		// operation. Walk backward from the stored state without
		// updating it — a later forward call will overwrite the state
		// with the correct forward-computed index.
		return anchorIndex(anchor, lastIndex, -1, teamSize), nil
	}
}

// commitCoverRotationState writes the actual-cover member to the
// cover_rotation_state row. The caller must call this after
// findCover has resolved the cover member — passing the member who
// actually covered, not the member the rotation algorithm started
// looking at. The next call then starts from the member after that
// one, so two consecutive calls always produce covers that are at
// least one member apart (modulo team size). The "only one
// person available" case (every other team member is on leave) is
// honored naturally: the same person covers repeatedly.
func (e *Engine) commitCoverRotationState(ctx context.Context, currentDate time.Time, index int, memberID string) error {
	truncated := currentDate.UTC().Truncate(dates.HoursPerDay * time.Hour)

	// The anchor is the last cover day written, in date order, and it
	// only moves forward. A leave that starts earlier than another is
	// walked after it, and its covers are older days: moving the
	// anchor back to them would make every later day derive from the
	// gap instead of from the day that was really last. R1 has the
	// same rule.
	//
	// The rule is in the statement, not in a read followed by a
	// write: two writers could both read the old anchor, both pass a
	// "do not move backwards" check, and the later write win.
	return e.db.AdvanceCoverRotationState(ctx, truncated, index, memberID)
}

// computeReassignRotationIndex is the ReassignCovers-side mirror of
// computeCoverRotationIndex. It uses the in-memory rotation state
// (reassignLastDate, reassignLastIndex) maintained by
// commitReassignRotationState across the days of a single reassign
// run — not the persisted reassign anchor.
//
// The persisted anchor is only written for record-keeping
// (debugging tools can read "the last time ReassignCovers ran").
// Reading it would walk BACKWARD over the leaves from the end of
// the previous reassign, which produces a different candidate
// than the forward walk from the empty state — the asymmetry that
// broke idempotency before this fix. By keeping the in-memory
// state forward-only, every reassign run is a pure function of
// the leaves' chronological order and the team composition.
//
// On the first call of a reassign run the in-memory state is
// zero-valued; we seed the candidate at index 0, the same default
// the ad-hoc path uses when the cover_rotation_state row is absent.
//
// The day is not consulted: the candidate is the member after the one
// who covered last in the run, whatever the order the days were
// walked in. The cursor stands where the last cover day of the run
// stands, so an overlapping leave does not walk the rotation
// backwards.
func (e *Engine) computeReassignRotationIndex(_ context.Context, _ time.Time, members []database.TeamMember) (int, error) {
	if len(members) == 0 {
		return 0, nil
	}
	return e.reassignWalk.indexFor(members), nil
}

// commitReassignRotationState updates the in-memory
// reassignLastDate / reassignLastIndex fields that
// computeReassignRotationIndex reads on the next day of the same
// reassign run.
//
// The reassign pass writes no row of its own: the persisted
// cover_rotation_state row belongs to the ad-hoc and batch paths, and
// the reassign pass keeps its own forward-only cursor so every run is
// a pure function of the leaves' chronological order and the team
// composition.
func (e *Engine) commitReassignRotationState(currentDate time.Time, index int, memberID string) {
	truncated := currentDate.UTC().Truncate(dates.HoursPerDay * time.Hour)
	e.reassignWalk.commit(truncated, index, memberID)
}

// r1RotationIndex returns the R1 (original-HAT) rotation index for
// currentDate, computed from the persisted R1 sub-state of
// cover_rotation_state. Unlike coverRotationIndex, this is a pure
// read: the state is NOT advanced as a side effect. Callers must
// persist the new state themselves (via UpsertR1RotationState)
// after they have actually written the corresponding original
// assignment — this is what gives the R1 rotation the property
// "only advances when a new original assignment is written". A
// failed write leaves the state untouched, so the next successful
// attempt picks up at the same index.
//
// The state shape is identical to R2's: a (last_date, last_index)
// pair. The index for a later date is the stored index plus the
// number of working days between, modulo teamSize. On the first
// call after a fresh database the R1 sub-state is null, so the
// function returns 0 (the first member in the alphabetical list)
// without persisting — the caller will write the state after the
// corresponding assignment lands.
//
// If a caller ever queries for a date before the stored state (which
// should not happen — the engine only looks forward), we walk
// backward from the stored state without updating it.
func (e *Engine) r1RotationIndex(ctx context.Context, currentDate time.Time, members []database.TeamMember) (int, error) {
	teamSize := len(members)
	if teamSize <= 0 {
		return 0, nil
	}
	currentDate = currentDate.UTC().Truncate(dates.HoursPerDay * time.Hour)

	lastDate, lastIndex, lastMemberID, err := e.db.GetR1RotationState(ctx)
	if err != nil {
		// sql.ErrNoRows is expected on the very first call: the
		// R1 sub-state hasn't been seeded yet. Return index 0
		// without persisting — the caller writes the state after
		// the assignment lands.
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, fmt.Errorf("read R1 rotation state: %w", err)
	}

	lastDate = lastDate.UTC().Truncate(dates.HoursPerDay * time.Hour)

	// The anchor: the slot of the member who was on duty last. The
	// rotation follows the member, not the slot number — the member
	// list is alphabetical, so a roster change shifts what every
	// slot means, and a slot anchor then hands the day after a
	// colleague joins back to the person who was on duty the day
	// before. The stored slot is the fallback for an anchor member
	// who has left the team.
	anchor := -1
	if lastMemberID != "" {
		anchor = memberSlot(members, lastMemberID)
	}

	switch {
	case currentDate.Equal(lastDate):
		return anchorIndex(anchor, lastIndex, 0, teamSize), nil

	case currentDate.After(lastDate):
		delta := e.workingDaysBetween(lastDate, currentDate)
		return anchorIndex(anchor, lastIndex, delta, teamSize), nil

	default:
		delta := e.workingDaysBetween(currentDate, lastDate)
		return anchorIndex(anchor, lastIndex, -delta, teamSize), nil
	}
}

// anchorIndex is the slot for a date: from the anchor member when the
// rotation has one, and from the stored slot when it does not.
func anchorIndex(anchor, lastIndex, delta, teamSize int) int {
	if anchor >= 0 {
		return modNonNegative(anchor+delta, teamSize)
	}
	return modNonNegative(lastIndex+delta, teamSize)
}

// memberSlot is the position of a member in the list, or -1 when they
// are not in it.
func memberSlot(members []database.TeamMember, memberID string) int {
	for i := range members {
		if members[i].ID == memberID {
			return i
		}
	}
	return -1
}

// workingDaysBetween counts working days in [from, to). Both arguments
// are expected to be midnight-UTC dates. A working day is a weekday
// that is not a holiday under the configured holiday checker.
func (e *Engine) workingDaysBetween(from, to time.Time) int {
	count := 0
	for d := from; d.Before(to); d = d.AddDate(0, 0, 1) {
		if e.shouldSkipDate(d) {
			continue
		}
		count++
	}
	return count
}

// modNonNegative returns x mod m in the range [0, m). Go's % operator
// returns a result with the sign of the dividend, which gives negative
// values for negative x; callers want a non-negative slot index.
func modNonNegative(x, m int) int {
	r := x % m
	if r < 0 {
		r += m
	}
	return r
}

// rotationSource selects which of the two cover rotation anchors
// processLeaveDate reads and writes. The ad-hoc source is what
// AssignCoversForLeave uses today; the reassign source is what
// ReassignCovers uses so it can walk leaves in chronological order
// without disturbing the state that single-call AssignCoversForLeave
// sees.
type rotationSource int

const (
	sourceAdHoc rotationSource = iota
	sourceReassign
	// sourceBatch is the batch pass over the active leave set: it
	// walks the leaves in a defined order (start date, then member)
	// from a clean cursor, so the split of the cover work is a
	// function of the rota rather than of the order the leave
	// requests arrived in.
	sourceBatch
)

// processLeaveDate handles a single day of leave and returns the
// cover member's id (empty if the day was skipped or no cover was
// found). The cover rotation index is computed from the date alone,
// so no startIndex is needed. The rotationSource picks which pair of
// compute/commit helpers to call, so the ad-hoc and reassign paths
// share the findCover/createCoverAssignment/recordActualCoverSlot
// logic but write to different state rows.
func (e *Engine) processLeaveDate(ctx context.Context, d time.Time, members []database.TeamMember, leave *database.LeaveRecord, leaveID string, src rotationSource) (string, error) {
	if e.shouldSkipDate(d) {
		return "", nil
	}

	dateStr := d.Format("2006-01-02")

	// The day's assignments, read once. Three functions below need
	// them — the original assignment, the existing cover and the
	// cover's own member — and each of them read the day again: a
	// five-day leave cost fifteen round trips for the same handful of
	// rows.
	dayAssignments, err := e.db.GetAssignmentsByDate(ctx, dateStr)
	if err != nil {
		return "", err
	}

	originalAssignmentID, err := e.ensureOriginalAssignment(dayAssignments, leave)
	if errors.Is(err, errMemberNotScheduled) {
		return "", nil
	}
	if err != nil {
		return "", err
	}

	// Get all leave records for this date to exclude them from cover selection
	allLeaves, err := e.db.GetLeaveByDate(ctx, dateStr)
	if err != nil {
		return "", err
	}

	// Two-phase cover assignment: compute the candidate slot,
	// let findCover resolve the actual cover (which may differ
	// from the candidate if the candidate is on leave), then
	// commit the actual-cover slot. Recording the slot of the
	// person who actually covered — not the slot the rotation
	// algorithm started looking at — is what keeps two
	// consecutive covers from landing on the same person when
	// the candidate is on leave.
	cover, err := e.leaveCoverCandidate(ctx, d, members, allLeaves, src)
	if err != nil {
		// Skip if no cover available - this is intentional
		if errors.Is(err, errNoCoverAvailable) {
			return "", nil
		}
		return "", err
	}

	// The reassign path keeps an existing cover unless the person
	// covering can no longer serve: the two paths compute the
	// cover from different rotation anchors, so a hook that
	// re-points a cover the ad-hoc path chose would change the
	// HAT for a day for no reason — the symptom this whole
	// exercise is about.
	actualCoverID, err := e.createCoverAssignment(ctx, dateStr, cover.ID, originalAssignmentID, src, func(memberID string) bool {
		return e.coverCanServe(memberID, members, allLeaves)
	}, dayAssignments)
	if err != nil {
		return "", err
	}

	if err := e.db.UpdateLeaveStatus(ctx, leaveID, "assigned"); err != nil {
		return "", err
	}

	e.recordActualCoverSlotFor(ctx, d, members, actualCoverID, src)

	return actualCoverID, nil
}

// coverCanServe reports whether the member can still cover the day
// they are covering: they must be an active team member and must
// not be on leave that day. A cover that fails this check is
// re-pointed, because it names someone who cannot take the duty.
func (e *Engine) coverCanServe(
	memberID string,
	members []database.TeamMember,
	leaves []database.LeaveRecord,
) bool {
	if memberSlot(members, memberID) < 0 {
		// Not an active team member any more.
		return false
	}
	for i := range leaves {
		if leaves[i].MemberID == memberID {
			return false
		}
	}
	return true
}

// computeRotationIndex picks the right compute helper for the source.
// Centralizing the switch keeps the ad-hoc / reassign contract on a
// single line in processLeaveDate so it's obvious which pairs of
// helpers the two paths share.
func (e *Engine) computeRotationIndex(ctx context.Context, d time.Time, members []database.TeamMember, src rotationSource) (int, error) {
	switch src {
	case sourceReassign:
		return e.computeReassignRotationIndex(ctx, d, members)
	case sourceBatch:
		return e.computeBatchRotationIndex(ctx, d, members)
	case sourceAdHoc:
		fallthrough
	default:
		return e.computeCoverRotationIndex(ctx, d, members)
	}
}

// recordActualCoverSlotFor commits the member that actually covered,
// not the member the rotation algorithm started looking at, to the
// rotation state of the given source.
//
// The rotation advances one member per cover (see
// computeCoverRotationIndex), so the next candidate is the member
// after the one who covered last: the covers of a long leave spread
// across the team instead of landing on the same colleague.
//
// Errors are intentionally ignored here — they are rare (DB-level
// failures on a single UPSERT) and the next call would re-derive a
// sensible state anyway. The leave itself has already been created
// and its status updated, so the user-facing flow is complete; a
// missed rotation commit only affects the distribution of covers on
// subsequent days, not the correctness of this one.
func (e *Engine) recordActualCoverSlotFor(ctx context.Context, d time.Time, members []database.TeamMember, coverID string, src rotationSource) {
	idx := memberSlot(members, coverID)
	if idx < 0 {
		return
	}
	switch src {
	case sourceReassign:
		e.commitReassignRotationState(d, idx, coverID)
	case sourceBatch:
		_ = e.commitBatchRotationState(ctx, d, idx, coverID)
	case sourceAdHoc:
		fallthrough
	default:
		_ = e.commitCoverRotationState(ctx, d, idx, coverID)
	}
}

// IsLeaveActive returns true if the status still requires cover
// assignments. Pending and assigned leaves are live; rejected,
// cancelled, and completed leaves are stale and do not trigger the
// cover path. Exported so the dashboard loader (and any other
// consumer that needs to reason about "is this leave still in effect
// for scheduling purposes") shares the engine's definition rather
// than duplicating it.
func IsLeaveActive(status string) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	return s == "pending" || s == "assigned"
}

// ensureOriginalAssignment finds the original assignment for the
// person on leave.
//
// The day's assignments come from the caller: they were read once for
// the whole leave-day, and this function is one of the three readers
// of the same day. Reading them again cost a round trip per
// leave-day, and the roster is short.
func (e *Engine) ensureOriginalAssignment(existingAssignments []database.RotaAssignment, leave *database.LeaveRecord) (string, error) {
	// First check if the person on leave is the original assignment
	for _, a := range existingAssignments {
		if a.MemberID == leave.MemberID && !a.IsCover {
			return a.ID, nil
		}
	}

	// If the person on leave is the cover, find the original assignment
	for _, a := range existingAssignments {
		if a.MemberID == leave.MemberID && a.IsCover && a.OriginalAssignmentID != nil {
			// The cover person is taking leave - return the original assignment they were covering
			return *a.OriginalAssignmentID, nil
		}
	}

	// No assignment found for this person on this date
	if len(existingAssignments) > 0 {
		return "", errMemberNotScheduled
	}

	return "", errMemberNotScheduled
}

// createCoverAssignment creates or updates a cover assignment for the given
// date. It is idempotent:
//   - if a cover already exists with the same member, it is a no-op;
//   - if a cover exists with a different member, the member_id is updated
//     to point at the new person (e.g. when a cover themselves take leave);
//   - if no cover exists, a new one is created.
//
// This idempotency is required because AssignCoversForLeave is invoked from
// multiple paths (web form, API, manual reprocess, HandleLeaveChange
// reconcile) and any of them may run more than once for the same leave.
//
// The reassign path (the startup hook and the reassign-covers command)
// keeps an existing cover as long as the person covering can still
// serve — canServe says so. The two paths read different rotation
// anchors, so a hook that re-pointed a cover the ad-hoc path chose
// would swap the HAT for a day on every deploy for no reason. A cover
// that cannot serve (the member left the team, or is on leave that
// day) is still re-pointed: there the on-disk cover is wrong.
//
// The return value is the member id of the cover that is on disk
// after the call. With an existing cover kept, that is the existing
// member, not the candidate the caller computed — the caller must
// record that member as the actual cover slot.
//
// IMPORTANT: this function leaves rows where is_swapped=1 alone as
// long as the member the swap put there can still serve. Those rows
// were created by a HAT day swap (see handleSwapRequestPost,
// ExecuteSwap) — the user / the swap owns them, not the cover
// scheduler. The production backup showed the bug: a Jone↔Alexey
// swap on Sep 17 ↔ Sep 7 cover was accepted (status='accepted'),
// the swap set is_swapped=1 on the Sep 7 cover, and then a later
// cover-scheduler run on Olga's Sep 7 leave re-pointed the cover
// to Aashish. The dashboard then showed Aashish as a swap partner
// even though the actual swap was Jone↔Alexey — the dashboard
// "swap icon" rendered on the wrong rows.
//
// A swapped row whose member can no longer serve is the other case:
// the member booked leave for that day, and a cover naming somebody
// who is away is not a cover. There the row is re-pointed, like any
// other cover that cannot serve.
func (e *Engine) createCoverAssignment(
	ctx context.Context,
	dateStr, coverMemberID, originalAssignmentID string,
	src rotationSource,
	canServe func(memberID string) bool,
	existingAssignments []database.RotaAssignment,
) (string, error) {
	// The day's assignments come from the caller: they were read
	// once for the whole leave-day.
	for _, a := range existingAssignments {
		if !a.IsCover {
			continue
		}
		if member, keep := keepExistingCover(a, coverMemberID, src, canServe); keep {
			return member, nil
		}
		// Cover exists but with a different member (e.g. the original
		// cover themselves took leave). Re-point the cover in place.
		return e.repointCover(ctx, dateStr, coverMemberID)
	}

	// No existing cover, create a new one.
	_, err := e.db.CreateRotaAssignment(ctx, dateStr, coverMemberID, true, &originalAssignmentID)
	if err != nil {
		if !isUniqueViolation(err) {
			return "", err
		}
		// Another writer put a cover on this day first. Theirs
		// stands, and the caller must record who is actually
		// covering — so read the day back.
		return e.coverMemberForDate(ctx, dateStr, coverMemberID)
	}
	return coverMemberID, nil
}

// keepExistingCover reports whether the cover already on the day has
// to stay, and which member is on it.
//
// A swap set the row: the swap owns it as long as the member it put
// there can still serve. A member who booked leave for that day
// cannot, and a cover naming somebody who is away is worse than a
// cover the swap did not choose.
//
// The cover already points at the right person: nothing to do.
//
// The reassign path keeps a cover whose member can still serve: the
// two paths read different rotation anchors, so a hook that
// re-pointed a cover the ad-hoc path chose would change the HAT for
// the day on every deploy.
func keepExistingCover(a database.RotaAssignment, coverMemberID string, src rotationSource, canServe func(memberID string) bool) (string, bool) {
	if a.IsSwapped && canServe(a.MemberID) {
		return a.MemberID, true
	}
	if a.MemberID == coverMemberID {
		return a.MemberID, true
	}
	if src == sourceReassign && canServe(a.MemberID) {
		return a.MemberID, true
	}
	return "", false
}

// coverMemberForDate returns the member holding the cover on the given
// date. It is the answer when another writer won the race to put the
// cover there: the caller records that member as the actual cover.
func (e *Engine) coverMemberForDate(ctx context.Context, dateStr, fallback string) (string, error) {
	assignments, err := e.db.GetAssignmentsByDate(ctx, dateStr)
	if err != nil {
		return fallback, err
	}
	for _, a := range assignments {
		if a.IsCover {
			return a.MemberID, nil
		}
	}
	return fallback, nil
}

// repointCover moves the cover on the given date to a different
// member, in place.
//
// A swapped row is re-pointed too: the caller only gets here when the
// member the swap put there can no longer serve, and a cover that
// names somebody who is away is not a cover.
func (e *Engine) repointCover(ctx context.Context, dateStr, coverMemberID string) (string, error) {
	dateTime, parseErr := time.Parse("2006-01-02", dateStr)
	if parseErr != nil {
		return "", parseErr
	}

	query := `UPDATE rota_assignments SET member_id = ? WHERE date = ? AND is_cover = 1`
	if _, err := e.db.ExecContext(ctx, query, coverMemberID, dateTime); err != nil {
		return "", err
	}
	return coverMemberID, nil
}
