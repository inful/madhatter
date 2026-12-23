package rota

import (
	"context"
	"fmt"
	"sort"

	"github.com/inful/madhatter/internal/database"
)

// ReassignResult summarizes a reassignment pass.
type ReassignResult struct {
	// LeavesProcessed is the number of leave rows that were walked.
	LeavesProcessed int
	// CoversChanged is the number of leaves whose cover set actually
	// moved during the run. For a multi-day leave that had one cover
	// member swapped, this increments by 1 (one leave changed), not
	// by the number of individual cover rows that flipped.
	CoversChanged int
	// Failures lists the leave IDs whose HandleLeaveChange call
	// returned an error. The runner continues past per-leave failures
	// so a single bad row doesn't strand the rest of the rota in a
	// half-reassigned state; the failures are surfaced here for the
	// caller to log or surface to the operator.
	Failures []string
}

// ReassignCovers re-runs the cover-assignment algorithm against every
// leave in the database. It is safe to invoke at any time and is
// designed to be called on every server startup.
//
// Idempotency contract: calling ReassignCovers twice on the same
// set of active leaves produces the same covers and the same
// reassign anchor. This relies on two things working together:
//
//  1. Leaves are processed in chronological order (start_date
//     ASC). Within a leave, days are processed in date order. The
//     rotation state advances forward only on each day; no
//     backward-walk happens, so the forward-walk asymmetry that
//     breaks idempotency on the ad-hoc path never fires here.
//
//  2. The reassign run uses the separate reassign rotation anchor
//     (last_reassign_date, last_reassign_index), not the ad-hoc
//     one (last_date, last_index). A reassign run therefore never
//     disturbs the state that AssignCoversForLeave (web form,
//     API, manual reprocess) reads. Ad-hoc calls between reassigns
//     advance the ad-hoc anchor; the next reassign starts from the
//     unchanged reassign anchor and produces the same result.
//
// The reassign anchor plays no role in computing covers — the
// rotation position is derived from the in-memory state of the
// reassign run itself (mirroring how the ad-hoc path walks
// forward from an empty state on the first call). The anchor is
// written at the end of the run as a "last completed reassign"
// checkpoint; it can be inspected for debugging but is not
// consulted by the algorithm.
//
// For active leaves (pending/assigned), the per-leave pipeline is
// reconcile + assign-with-reassign-anchor; for completed/inactive
// leaves the cover is left alone (the reconciler keeps it — it is the
// history of who covered for whom — and
// AssignCoversForLeaveWithReassignAnchor short-circuits on inactive
// status).
//
// The runner continues past per-leave errors: a single broken row
// (e.g. an FK violation from a deleted member) does not abort the
// whole pass. The failed leave IDs are collected in Result.Failures
// and the function still returns nil in that case so the startup
// hook can come up cleanly; callers that want fail-fast behavior
// can check len(Result.Failures) > 0.
//
// The cost on a steady-state rota is O(N) DB queries where N is the
// number of leaves, dominated by two GetAssignmentsByDateRange calls
// per leave for the before/after diff. For a typical 14-day window
// with a handful of active leaves, this is a few milliseconds.
//
// This is the self-healing property that lets a future algorithm
// change be deployed without a data migration: the new binary ships
// a different algorithm, the startup hook runs ReassignCovers, and
// any leaves whose cover would differ under the new algorithm are
// rewritten in place.
func (sm *ScheduleMaintenance) ReassignCovers(ctx context.Context) (ReassignResult, error) {
	leaves, err := sm.db.GetLeaveRecords(ctx)
	if err != nil {
		return ReassignResult{}, fmt.Errorf("reassign-covers: list leaves: %w", err)
	}

	// Process in chronological order. GetLeaveRecords orders DESC,
	// so sort here in Go rather than changing the SQL contract
	// (the SQL contract is shared with the admin UI which wants
	// newest first). The ID breaks ties: the reassign run walks the
	// leaves in order and carries the rotation position across
	// them, so two leaves starting on the same day must be walked in
	// the same order every run — otherwise the run is not
	// reproducible and the next deploy would move covers around.
	sort.Slice(leaves, func(i, j int) bool {
		if !leaves[i].StartDate.Equal(leaves[j].StartDate) {
			return leaves[i].StartDate.Before(leaves[j].StartDate)
		}
		return leaves[i].ID < leaves[j].ID
	})

	// The reassign pass keeps its rotation cursor on the shared
	// Engine, so it runs under the same lock as the batch pass: two
	// passes at once would interleave one cursor and the covers would
	// depend on which one won the race.
	sm.engine.walkMu.Lock()
	defer sm.engine.walkMu.Unlock()

	// Reset the in-memory reassign state so each run starts from a
	// clean seed (index 0). Without this reset, a subsequent run
	// would inherit the previous run's last-day state, and the
	// multi-day leaves processed earlier in this run would
	// forward-walk from a date that's actually older than them.
	// Deferred so a panic in the per-leave loop still leaves the
	// engine in a clean state for the next call.
	sm.engine.reassignWalk.reset()
	defer sm.engine.reassignWalk.reset()

	result := ReassignResult{}
	failed := make(map[string]bool)
	beforeCovers := make(map[string]map[string]string, len(leaves))
	for i := range leaves {
		l := &leaves[i]
		// The covers as they are now, for this leave and before
		// this leave's own change: a leave is counted as changed
		// only by its own change, so a later leave that moves a
		// shared cover must not be counted against an earlier one.
		// The snapshot is taken per leave, so the pass cannot batch
		// it into one query.
		//
		// An inactive leave is not snapshotted: the engine does not
		// assign covers for it, so its cover set cannot change. The
		// snapshots are two range queries per leave, and the pass
		// walks every leave ever filed at every deploy.
		if IsLeaveActive(l.Status) {
			snapshot, snapErr := snapshotCoversForLeaves(ctx, sm.db, []database.LeaveRecord{*l})
			if snapErr != nil {
				// The leave is skipped: without its covers the pass
				// cannot tell what changed, and guessing would tell
				// the whole team their duty moved.
				result.Failures = append(result.Failures, l.ID)
				failed[l.ID] = true
				continue
			}
			beforeCovers[l.ID] = snapshot[l.ID]
		}
		if err := sm.reassignHandleLeaveChange(ctx, l); err != nil {
			// Continue past per-leave failures: one broken row must
			// not strand the rest of the rota in a half-reassigned
			// state. The caller (cmd hook or CLI) decides whether to
			// log Failures or surface them.
			result.Failures = append(result.Failures, l.ID)
			failed[l.ID] = true
			continue
		}
		result.LeavesProcessed++
	}

	members, membersErr := sm.db.GetActiveTeamMembers(ctx)
	if membersErr != nil {
		return result, membersErr
	}

	sm.reportCoverChanges(ctx, leaves, failed, beforeCovers, members, &result)
	return result, nil
}

// reportCoverChanges counts the covers that changed and tells the
// members they changed for.
//
// The colleague who was put on duty is told. The pass used to fire no
// events at all: a cover it CREATED — a leave filed while the server
// was down, or a day added to the rota after the leave — left a
// colleague on the rota who never heard about it.
func (sm *ScheduleMaintenance) reportCoverChanges(ctx context.Context, leaves []database.LeaveRecord, failed map[string]bool, beforeCovers map[string]map[string]string, members []database.TeamMember, result *ReassignResult) {
	for i := range leaves {
		l := &leaves[i]
		if failed[l.ID] {
			continue
		}
		before, tracked := beforeCovers[l.ID]
		if !tracked {
			// An inactive leave: the pass reconciled it, but nothing
			// it did could have moved a cover.
			continue
		}
		snapshot, snapErr := snapshotCoversForLeaves(ctx, sm.db, []database.LeaveRecord{*l})
		if snapErr != nil {
			continue
		}
		after := snapshot[l.ID]
		if sameCoverSet(before, after) {
			continue
		}
		result.CoversChanged++
		sm.notifyCoverChanges(ctx, l, members, before, after)
	}
}

// notifyCoverChanges tells the members whose cover changed in one
// leave.
func (sm *ScheduleMaintenance) notifyCoverChanges(ctx context.Context, l *database.LeaveRecord, members []database.TeamMember, before, after map[string]string) {
	gained, lost := coverChanges(before, after)
	sm.engine.fireCover(ctx, l, members, gained, "")
	for memberID, dates := range lost {
		if _, still := gained[memberID]; still {
			continue
		}
		sm.engine.fireCoverMoved(ctx, l, members, memberID, dates)
	}
}

// reassignHandleLeaveChange is the reassign-side mirror of
// HandleLeaveChange. Same reconcile + assign flow, but the assign
// step uses the reassign rotation anchor instead of the ad-hoc one.
// Notifications are intentionally skipped here — the same cover may
// be assigned twice (first by the ad-hoc path, then again by the
// reassign path) and only the first notification should fire.
//
// The anchor that AssignCoversForLeaveWithReassignAnchor reads and
// writes is intentionally a no-op for the idempotency-correct
// implementation: the rotation index is derived from the reassign
// run's in-memory state (which mirrors the ad-hoc path's forward
// walk from an empty state), not from the persisted anchor. The
// anchor is still written at the end as a record of "the last time
// ReassignCovers ran", but it is not consulted by the algorithm
// itself.
func (sm *ScheduleMaintenance) reassignHandleLeaveChange(ctx context.Context, l *database.LeaveRecord) error {
	// A completed leave keeps its covers: the reconciler judges a
	// cover stale when the leaver is no longer away, and a finished
	// absence is still an absence. Reconciling it is two range
	// queries and a delete scan for nothing, and the pass runs over
	// every leave ever filed at every deploy.
	if l.Status != database.LeaveStatusCompleted {
		if err := sm.reconcileCoversForDateRange(ctx, l.StartDate, l.EndDate); err != nil {
			return err
		}
	}
	return sm.engine.AssignCoversForLeaveWithReassignAnchor(ctx, l.ID)
}

// snapshotLeaveCovers returns a map of date -> cover member id for every
// day in the leave's date range. The map only contains dates that
// actually have a cover; a date with no cover (e.g. weekend, leave
// member not scheduled) is absent. Used to diff before/after a
// reassignment pass.
//
// One database round-trip per leave via GetAssignmentsByDateRange,
// snapshotCoversForLeaves snapshots the covers of every leave in one
// query.
//
// The batch pass took two range queries per leave — one before the
// pass and one after — to see which covers changed. Twenty pending
// absences meant forty queries; one query over the span of all of
// them answers the same question.
//
// The map is keyed by leave id, and each leave's own dates hold its
// own covers: a cover on a day two leaves share is counted for both.
func snapshotCoversForLeaves(ctx context.Context, db *database.DB, leaves []database.LeaveRecord) (map[string]map[string]string, error) {
	out := make(map[string]map[string]string, len(leaves))
	if len(leaves) == 0 {
		return out, nil
	}

	// The span of all the leaves: the earliest start to the latest
	// end.
	from, to := leaves[0].StartDate, leaves[0].EndDate
	for i := range leaves {
		if leaves[i].StartDate.Before(from) {
			from = leaves[i].StartDate
		}
		if leaves[i].EndDate.After(to) {
			to = leaves[i].EndDate
		}
	}

	assignments, err := db.GetAssignmentsByDateRange(
		ctx,
		from.Format("2006-01-02"),
		to.Format("2006-01-02"),
	)
	if err != nil {
		// The error goes to the caller. A failed snapshot used to
		// come back as an empty set, which the caller read as
		// "everything changed": every leave looked changed and every
		// cover member was told their duty had moved — for days they
		// still hold.
		return nil, fmt.Errorf("snapshot covers: %w", err)
	}

	// The cover of each date, once.
	coverByDate := make(map[string]string)
	for i := range assignments {
		if assignments[i].IsCover {
			coverByDate[assignments[i].Date] = assignments[i].MemberID
		}
	}

	for i := range leaves {
		out[leaves[i].ID] = coversForLeave(leaves[i], coverByDate)
	}
	return out, nil
}

// coversForLeave returns the cover of each day the leave covers.
func coversForLeave(leave database.LeaveRecord, coverByDate map[string]string) map[string]string {
	covers := make(map[string]string)
	if leave.EndDate.Before(leave.StartDate) {
		return covers
	}
	for d := leave.StartDate; !d.After(leave.EndDate); d = d.AddDate(0, 0, 1) {
		key := d.Format("2006-01-02")
		if member, ok := coverByDate[key]; ok {
			covers[key] = member
		}
	}
	return covers
}

// sameCoverSet reports whether two cover snapshots are identical.
func sameCoverSet(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
