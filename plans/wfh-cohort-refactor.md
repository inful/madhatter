# WFH Cohort Refactor

Branch: `refactor/wfh-cohort` (worktree at `/Users/inful/Code/local/madhatter-wfh-cohort`)

## Goal

Eliminate the six near-identical "compute on-site cohort for date X" implementations
currently scattered across the WFH feature. Introduce a single `Cohort` type that
owns the per-date snapshot of who's on-site, on leave, WFH, exempt, etc., and
migrate every caller to use it.

Side benefits:

- Replaces an O(n) `GetActiveTeamMembers` linear scan in
  `internal/web/wfh_handlers.go:enrichWithMemberName` with a direct
  `GetMemberByID` lookup (O(log n) via the primary key).
- Lets every cohort-projection test be a pure data-transform test instead of a
  full DB-fixture test.
- Makes the picker / settlement / co-presence / swap paths share one definition
  of "on-site" for the first time.

## Out of scope (deliberate)

- The dashboard's `countActiveLeaveToday` filter is **intentional**, pinned by
  `TestLoadChairsData_StaleLeaveIgnored` (rejected leaves must be ignored) and
  `TestLoadChairsData_PendingWFHIgnored`. The dashboard shows "confirmed leave"
  while the WFH service uses "any leave row" — that's a feature distinction,
  not a bug. The Cohort refactor doesn't touch the dashboard.
- Public API of `wfh.Service` is preserved (`EligibleSwapTargets`,
  `AssignWFHForDate`, `WriteCoPresenceForPastDate`, `SettlePendingRequests`
  keep their signatures).
- No SQL changes, no migration, no template changes, no public-facing
  behaviour change.

## Testing gaps identified (before the refactor)

1. No direct unit tests for the six "on-site cohort" implementations
   (`onSiteCohortIDs`, `settleDate`'s inline compute, `EligibleSwapTargets`,
   `runPicker`'s inline compute, `assignCandidates`, `pickerCohortIDs`).
   All coverage is indirect via the public `AssignWFHForDate` / `Settle*` tests.
2. No direct unit tests for the four helper functions:
   `leaveMemberIDsForDate`, `memberIDsFromWFHRequests`, `countUniqueMembers`,
   `permanentWFHMemberIDs`.
3. No direct unit test for `enrichWithMemberName` (the O(n) lookup).

After the refactor, every caller goes through `Cohort`, so `Cohort` tests are
the safety net for the entire feature.

## The refactor (target shape)

New file `internal/wfh/cohort.go`:

```go
// Cohort is the per-date snapshot of who's on-site, on leave, WFH, etc.
// for a single calendar date. Build it once with NewCohort and reuse
// the same snapshot for every projection the caller needs: the picker
// candidate set, the eligible-swap-target set, the slots-used count
// for settlement, the on-site ID list for the co-presence writer, and
// the on-site headcount.
//
// Cohort follows the WFH service's view of "on leave": any leave row
// for the date counts, regardless of leave status. The dashboard's
// "confirmed leave" view (status in {pending, assigned}) is a
// different contract and is intentionally not modelled here.
type Cohort struct {
    Date         string
    All          []database.TeamMember
    OnLeave      map[string]struct{}
    PermanentWFH map[string]struct{}
    ApprovedWFH  map[string]struct{}
    Exempt       map[string]struct{}
    // pre-computed projections
    onSite    []database.TeamMember
    onSiteIDs []string
}

func (s *Service) NewCohort(ctx context.Context, date string) (*Cohort, error)

// SlotsUsed returns the count of members unavailable for on-site duty
// (on leave OR approved WFH), counting each member only once. The
// settleDate floor math uses this number to compute availableSlots.
func (c *Cohort) SlotsUsed() int

// OnSite returns the active members who are NOT on leave, NOT
// permanent WFH, and NOT approved WFH for this date — i.e. the
// people who would be in the office today.
func (c *Cohort) OnSite() []database.TeamMember

// OnSiteIDs is the ID projection of OnSite, used by the co-presence
// writer to enumerate C(n, 2) pairs.
func (c *Cohort) OnSiteIDs() []string

// OnSiteIDsCapped returns the first n on-site IDs. The picker's
// co-presence cohort uses this to fit the SQL's fixed IN-list
// placeholder count (coPresenceCohortCap = 3).
func (c *Cohort) OnSiteIDsCapped(n int) []string

// Candidates returns the active members who could be assigned WFH:
// not permanent WFH, not exempt, not on leave, not already WFH.
// This is the picker's candidate pool.
func (c *Cohort) Candidates() []database.TeamMember

// EligibleSwapTargets returns the active members who could swap
// onto this date: not the requester, not on leave, not WFH today,
// not exempt. Mirrors the picker's candidate filter plus the
// requester exclusion.
func (c *Cohort) EligibleSwapTargets(requesterID string) []database.TeamMember
```

The constructor issues the three SQL lookups
(`GetActiveTeamMembers`, `GetLeaveByDate`, `GetWFHRequestsByDateAndStatus`)
once, and pre-computes `OnSite` / `OnSiteIDs` once. Every projection is
O(1) over the in-memory snapshot.

## TDD phases

### Phase 0: baseline

- `go test ./...` — must pass on the branch as-is.
- `golangci-lint run` — must report 0 issues.

### Phase 1: TDD red — write failing tests for the Cohort contract

File: `internal/wfh/cohort_test.go`

Test list (table-driven where it makes sense):

- `TestNewCohort_AllActiveMembers` — base case: 3 members, no leave, no WFH, no permanent.
- `TestNewCohort_ExcludesInactiveMembers` — `IsActive=false` members are not in `All`.
- `TestNewCohort_LeaveRowsCountedRegardlessOfStatus` — pinned contract: a
  `rejected` leave row IS counted in `OnLeave`. This is the WFH service's
  view; the dashboard's stricter filter is a separate concern.
- `TestNewCohort_PermanentWFHExcludedFromOnSite` — `IsPermanentWFH=true`
  members are in `PermanentWFH` and excluded from `OnSite`.
- `TestNewCohort_ApprovedWFHExcludedFromOnSite` — approved WFH rows go
  to `ApprovedWFH` and exclude those members from `OnSite`.
- `TestNewCohort_PendingWFHDoesNotExclude` — pending WFH rows do NOT
  exclude the member from `OnSite` (settlement hasn't approved them yet).
- `TestNewCohort_RecurringWFHMaterializedAsApproved` — recurring-WFH
  rows have `status=approved` after materialization, so they exclude
  the member.
- `TestNewCohort_EmptyTeam` — zero members, no error.
- `TestCohort_SlotsUsed_LeaveAndWFHUnique` — leave ∪ approved WFH,
  count once each.
- `TestCohort_SlotsUsed_MemberWithBothLeaveAndWFHCountsOnce` — the
  double-counting guard.
- `TestCohort_OnSite_ExcludesLeaveAndPermanentAndApproved` — the
  primary projection.
- `TestCohort_OnSiteIDs_MatchesOnSite` — IDs and full rows agree.
- `TestCohort_OnSiteIDsCapped_TruncatesAtN` — the co-presence cap
  behavior.
- `TestCohort_Candidates_ExcludesPermanentExemptLeaveWFH` — picker
  candidate filter.
- `TestCohort_EligibleSwapTargets_ExcludesRequesterAndLeaveAndWFH` —
  swap dropdown filter.
- `TestCohort_EligibleSwapTargets_ExcludesExempt` — exempt members
  can't be swap targets.

All tests use the existing `setupWFHTestDB` fixture (already in
`service_test.go`); no new test infra.

Run `go test ./internal/wfh -run Cohort` — **must fail with "undefined: Cohort" or
"undefined: NewCohort"** for the right reason (the type doesn't exist yet).

Commit: `test(wfh): add failing tests for new Cohort type`

### Phase 2: TDD green — implement Cohort

Implement `internal/wfh/cohort.go` per the target shape above.

Run `go test ./internal/wfh -run Cohort` — must pass.

Run the full test suite to verify the new type didn't break anything
(only adding new code, no existing call sites touched yet):

`go test ./...`

`golangci-lint run` — must report 0 issues.

Commit: `feat(wfh): add Cohort type for per-date on-site snapshot`

### Phase 3: TDD refactor — migrate the 5 call sites

For each migration, the existing test suite (18 picker tests + 84KB of
service tests + dashboard tests) acts as the safety net. If a migration
breaks behavior, the test fails.

**Migration 1: `onSiteCohortIDs` and `WriteCoPresenceForPastDate`** (the
canonical version, used only by the co-presence writer).

- Before: `WriteCoPresenceForPastDate` calls `s.onSiteCohortIDs(ctx, dateStr)`.
- After: `WriteCoPresenceForPastDate` calls `s.NewCohort(ctx, dateStr)` and
  passes `cohort.OnSiteIDs()` to `writeCoPresencePairs`.
- The old `onSiteCohortIDs` method is deleted; the only other caller was
  itself (recursive refactor).
- Tests: `TestWriteCoPresenceForPastDate_*` (3 tests in
  `service_picker_test.go`).
- `golangci-lint run` clean.
- Commit: `refactor(wfh): migrate WriteCoPresenceForPastDate to Cohort`

**Migration 2: `pickerCohortIDs` in `runPicker`**

- Before: `runPicker` calls `s.pickerCohortIDs(ctx, date, candidates)`.
- After: `runPicker` builds a `Cohort` (already has one for the cap math) and
  calls `cohort.OnSiteIDsCapped(coPresenceCohortCap)`.
- The `pickerCohortIDs` method is deleted.
- Tests: `TestAssignWFHForDate_CoPresenceTiebreaker_PrefersRecentCohort`,
  `TestAssignWFHForDate_CoPresence_EmptyCohort`, and 14 other picker tests.
- Commit: `refactor(wfh): migrate picker cohort lookup to Cohort`

**Migration 3: `settleDate`**

- Before: `settleDate` re-implements the three SQL lookups inline to compute
  `slotsUsed := countUniqueMembers(onLeaveIDs, memberIDsFromWFHRequests(approvedWFH))`.
- After: `settleDate` builds a `Cohort` and uses `cohort.SlotsUsed()`.
- Tests: `TestSettleDate_*` cases in `service_test.go` (the 84KB file has
  many).
- Commit: `refactor(wfh): migrate settleDate to Cohort`

**Migration 4: `assignCandidates` in `service_picker.go`**

- Before: `runPicker` calls `s.assignCandidates(members, onLeaveIDs, approvedIDs)`.
- After: `runPicker` calls `cohort.Candidates()`.
- The `assignCandidates` method is deleted.
- Tests: `TestAssignWFHForDate_PermanentWFHExcluded`,
  `TestAssignWFHForDate_ExemptFromAssignmentExcluded`, and all picker
  tests.
- Commit: `refactor(wfh): migrate assignCandidates to Cohort.Candidates`

**Migration 5: `EligibleSwapTargets`**

- Before: `EligibleSwapTargets` re-implements the three lookups inline.
- After: `EligibleSwapTargets` builds a `Cohort` and calls
  `cohort.EligibleSwapTargets(requesterID)`.
- The public method `Service.EligibleSwapTargets` keeps its signature.
- Tests: web/handler tests for the swap form dropdown.
- Commit: `refactor(wfh): migrate EligibleSwapTargets to Cohort`

### Phase 4: remove the now-unused helper functions

After Phase 3, the following have zero callers and can be deleted:

- `leaveMemberIDsForDate` (service.go:1392)
- `memberIDsFromWFHRequests` (service.go:1405)
- `countUniqueMembers` (service.go:1413)

The `permanentWFHMemberIDs` helper is still used (by the Cohort
constructor). It can be folded into `Cohort` as a private method, or
left as a package-level function. Decision: leave it as a free function
— it has zero side effects and is trivially testable.

`go test ./...` and `golangci-lint run` must pass.

Commit: `refactor(wfh): remove obsolete on-site helper functions`

### Phase 5: perf fix — `enrichWithMemberName`

`internal/web/wfh_handlers.go:572-580`:

```go
// Before
func enrichWithMemberName(ctx context.Context, db *database.DB, req *database.WFHRequest) {
    members, _ := db.GetActiveTeamMembers(ctx)  // O(n) DB load
    for _, m := range members {                  // O(n) scan
        if m.ID == req.MemberID {
            req.MemberName = m.Name
            return
        }
    }
}

// After
func enrichWithMemberName(ctx context.Context, db *database.DB, req *database.WFHRequest) {
    m, err := db.GetMemberByID(ctx, req.MemberID)  // O(log n) via PK
    if err != nil {
        return
    }
    req.MemberName = m.Name
}
```

This is a pure perf change. The admin WFH page renders many rows, so
the admin page is currently O(rows × members) DB load + scan. After:
O(rows) single-row lookups.

`go test ./...` must pass (the function silently no-ops on missing
member, same as before).

Commit: `perf(wfh): use GetMemberByID in enrichWithMemberName`

## Commit plan (summary)

| # | Commit | Files | What it proves |
|---|--------|-------|----------------|
| 1 | `test(wfh): add failing tests for new Cohort type` | `cohort_test.go` | TDD red — the contract is pinned before any code |
| 2 | `feat(wfh): add Cohort type for per-date on-site snapshot` | `cohort.go` | TDD green — the type exists and the tests pass |
| 3 | `refactor(wfh): migrate WriteCoPresenceForPastDate to Cohort` | `service.go` | One call site down; co-presence tests still pass |
| 4 | `refactor(wfh): migrate picker cohort lookup to Cohort` | `service_picker.go` | Picker co-presence tests still pass |
| 5 | `refactor(wfh): migrate settleDate to Cohort` | `service.go` | Settlement tests still pass |
| 6 | `refactor(wfh): migrate assignCandidates to Cohort.Candidates` | `service_picker.go` | Picker candidate tests still pass |
| 7 | `refactor(wfh): migrate EligibleSwapTargets to Cohort` | `service.go` | Swap form tests still pass |
| 8 | `refactor(wfh): remove obsolete on-site helper functions` | `service.go` | Dead code gone; nothing breaks |
| 9 | `perf(wfh): use GetMemberByID in enrichWithMemberName` | `wfh_handlers.go` | Admin WFH page renders faster |

Each commit is atomic, self-contained, and bisects cleanly. The whole
suite (`go test ./...`) and lint (`golangci-lint run`) pass after every
commit.

## Risk

- **No public API changes.** Every `Service` method keeps its signature.
- **No SQL changes.** The three DB lookups stay exactly as they are.
- **No user-visible behaviour change.** The dashboard stays untouched;
  the WFH-internal view of "on leave" is preserved (any leave row counts).
- **Test impact.** The 18 picker tests, the 84KB of service tests, and
  the swap-form tests act as the safety net for each migration. The new
  `cohort_test.go` is the safety net for the Cohort contract.
- **Perf change (commit 9).** O(n)→O(log n) is strictly faster; behaviour
  is preserved (silent no-op on missing member, same as before).

## Exit criteria

1. `go test ./...` passes.
2. `golangci-lint run` reports 0 issues.
3. `gofumpt -w .` makes no changes.
4. Git log shows 9 atomic conventional commits, each independently
   buildable and testable.
5. `cohort.go` exists with the full type; the 8 obsolete helpers
   (`onSiteCohortIDs`, `assignCandidates`, `pickerCohortIDs`,
   `leaveMemberIDsForDate`, `memberIDsFromWFHRequests`,
   `countUniqueMembers`, plus the 2 inline re-implementations in
   `settleDate` and `EligibleSwapTargets`) are gone.
6. `enrichWithMemberName` uses `GetMemberByID`.
