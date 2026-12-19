# Refactor: Split `internal/wfh/service.go` along responsibility boundaries

## Metadata

- **Branch**: `refactor/split-wfh-service` (already created from `main`)
- **Goal**: Replace `internal/wfh/service.go` (1478 lines, 116 symbols, 7+ responsibilities) with responsibility-scoped sibling files. Zero behaviour change. Strict TDD. Test gaps closed first.
- **Surface area**: no exported names added, removed, renamed, or had their signature altered. The `Service` struct and all of its methods keep their receivers and signatures.
- **Out of scope**: turning clusters into their own types (e.g. `QuotaCalculator`, `Settler`), introducing interfaces, DI refactors. These are follow-ups the split may enable, but they are NOT part of this PR.

## Current state

| Metric | Value |
|---|---|
| File | `internal/wfh/service.go` |
| Lines | 1478 |
| Symbols | 116 (16 constants, 60 functions / methods, 1 type alias, 2 structs + many fields) |
| Responsibility clusters | 9 |
| Complexity (gini outlier) | top outlier at 399 (38% over the runner-up at 353) |
| Cyclop-limit pressure | 14 private helpers extracted purely to keep orchestrators under the cyclomatic-complexity budget of 10 |

**Existing sibling files already carved out of the same `Service` struct:**
- `service_picker.go` — seat-cap picker
- `recurring_materializer.go` — recurring-WFH materializer
- `scheduler.go` — background scheduler

The split has happened incrementally; `service.go` is the residue. This plan extends the established pattern to the remaining nine clusters.

## Method inventory & test coverage audit

Every method on `*Service` (and the package-level helpers in `service.go`). "Direct test" means a test whose purpose is to exercise the method in isolation. "Untouched" means no test exercises it.

### Public methods

| Method | Direct test | Notes |
|---|---|---|
| `LoadConfigFromEnv` | ✓ | `TestLoadConfigFromEnv_DefaultsAndOverrides`, `_DefaultSettlementWindowCoversAPeriod`, `_DefaultSettlementIntervalIsSubHour`, `TestSchedulerInterval_OverrideFromEnv` |
| `Config.Validate` | ✓ | `TestConfigValidate_RetentionMustBeAtLeastHorizon` |
| `NewService` | ✓ | exercised by every test via `setupWFHTestDB` |
| `SetNotifier` | ✓ | exercised by `TestSettlePendingRequests_FiresNotifierForEachTransition` |
| `Service.Config()` (getter) | ✓ | exercised by `TestService_PurgePastPeriods` and friends |
| `ComputePeriodBounds` | ✓ | `TestComputePeriodBounds_AcrossAnchorBoundaries` |
| `IsPurgeEnabled` | ✓ | `TestService_PurgePastPeriods_PurgeFlagOff`, `_WFHDisabled` |
| `IsEnabled` | ⚠ **gap** | only transitive — directly called from `cmd/root.go`, `internal/api/handlers_wfh.go`, `internal/web/dashboard.go`; no unit test of the one-line policy |
| `PurgePastPeriods` | ✓ | 4 tests |
| `PurgePastPeriodsDryRun` | ✓ | `TestService_PurgePastPeriods_DryRunDoesNotDelete` |
| `GetQuotaStatus` | ✓ | 3 tests |
| `GetQuotaStatusForDate` | ✓ | `TestGetQuotaStatusForDate_MirrorsCheckQuotaAcrossPeriods` |
| `IsHoliday` | ✓ | 6 tests |
| `CanWithdraw` | ✓ | via `internal/web/enrich_wfh_requests_test.go` (comprehensive) |
| `MaxRequestDate` | ✓ | `TestService_MaxRequestDate` |
| `ValidateRequestDate` | ✓ | `TestService_ValidateRequestDate` |
| `CheckQuota` | ✓ | 6 tests |
| `SettlePendingRequests` | ✓ | 8 tests |
| `WriteCoPresenceForPastDate` | ✓ | 3 tests |
| `AutoCancelExpiredSwaps` | ✓ | `TestService_AutoCancelExpiredSwaps` |
| `BackfillCoPresence` | ⚠ **gap** | only exercised as side effect of `SettlePendingRequests`; loop bounds + CoPresence kill switch + weekend-skip + safety multiplier are real code without a direct test |
| `ReportToday` | ✓ | 6 tests |
| `SignalOnSiteToday` | ✓ | 3 tests |
| `SignalOnSiteOnDate` | ✓ | 5 tests |
| `AdminReassignWFH` | ✓ | 2 tests |
| `MarkWFH` | ✓ | 5 tests |
| `EligibleSwapTargets` | ⚠ **gap** | only exercised via web swap-handler integration; the four independent filter conditions (active, not requester, not exempt, not on leave, not WFH) deserve a direct unit test |
| `ResolveMemberName` | ⚠ **gap** | public wrapper; only exercised via notifier paths; the nil-/empty-id + lookup-error branches have no direct test |
| `MinOnsiteCount` | ⚠ **gap** | pure function, called from settlement and dashboard; boundary cases (percentage > 100, percentage = 0, `totalActive = 0`) are not pinned |

### Private helpers

| Helper | Direct test | Notes |
|---|---|---|
| `defaultSettlementIntervalFromEnv` | ✓ | via `TestLoadConfigFromEnv_DefaultSettlementIntervalIsSubHour` |
| `previousPeriodStart` | ✓ | via `TestScheduler_PurgesPastPeriodsWhenEnabled`, `_SkipsPurgeWhenPurgeDisabled` |
| `settleDate` | ✓ | via `TestSettlePendingRequests_*` |
| `settleAssignmentPass` | ✓ | via `TestSettlePendingRequests_PickerRunsOverSettlementWindow`, `_PickerRunsOverCapWithNoPending` |
| `prioritisePending` | ✓ | `TestPrioritisePending_SortsByUsageThenCreatedAt` |
| `pastDateGuard` | ✓ | via `TestWriteCoPresenceForPastDate_TodayIsNoOp` |
| `onSiteCohortIDs` | ✓ | via `TestAssignWFHForDate_*` |
| `writeCoPresencePairs` | ✓ | via `TestWriteCoPresenceForPastDate_*` |
| `withdrawApprovedRowOnDate` | ✓ | via `TestSignalOnSiteToday_*`, `TestSignalOnSiteOnDate_*` |
| `adminReassignTargetOK` | ✓ | via `TestService_AdminReassignWFH*` |
| `adminReassignNotify` | ✓ | via `TestService_AdminReassignWFH` |
| `adminReassignResultID` | ✓ | via `TestService_AdminReassignWFH` |
| `markWFHValidateDate` | ✓ | via `TestMarkWFH_RejectsNonTodayDate` |
| `markWFHValidateMember` | ✓ | via `TestMarkWFH_CreatesAdminMarkedRow` |
| `markWFHBuildRequest` | ✓ | via `TestMarkWFH_CreatesAdminMarkedRow` |
| `markWFHNotify` | ✓ | via `TestMarkWFH_CreatesAdminMarkedRow` |
| `reportTodayValidate` | ✓ | via `TestReportToday_HolidayFails`, `_FeatureDisabled` |
| `reportTodayReRead` | ✓ | via `TestReportToday_HappyPath_Approves` |
| `fireWFHStateChanged*` (3) | ✓ | via `TestSettlePendingRequests_FiresNotifierForEachTransition` |
| `resolveMemberName` | ✓ | via notifier tests |
| `leaveMemberIDsForDate` | ✓ | via `TestAssignWFHForDate_*` |
| `permanentWFHMemberIDs` | ⚠ **gap** | pure helper, 9 lines, no direct test |
| `memberIDsFromWFHRequests` | ⚠ **gap** | pure helper, 7 lines, no direct test |
| `countUniqueMembers` | ⚠ **gap** | pure helper, 9 lines, no direct test |
| `denialReason` | ⚠ **gap** | pure formatter, only verified via the denial tests reading the recorded reason; the actual string format is not pinned |

### Package-level helpers in `service.go`

| Helper | Direct test | Notes |
|---|---|---|
| `todayUTC()` | implicit | used everywhere; clock is local |
| `slog` usage | implicit | not tested |

## Testing gaps that must be filled before the refactor

**Tier 1 — public methods with no direct unit test (HIGH priority, all 4 must be filled):**

1. **`IsEnabled`** — one-line, but the policy point ("the feature is active") is what gates dashboard buttons, the API handler, and the CLI. A direct unit test pins the one-line policy and ensures future refactors don't accidentally widen or narrow the gate.
2. **`MinOnsiteCount`** — pure function, 8 lines, called from `settleDate` and `dashboard_data.go`. Boundary cases matter:
   - `totalActive = 0` → result is `MinOnsiteAbsolute` (formula: `0 * pct / 100 = 0`, then `max(0, abs) = abs`).
   - percentage below 100, absolute larger → absolute wins.
   - percentage larger than absolute → percentage wins.
   - percentage 100 with `totalActive = 1` → `ceil(1.0) = 1`.
3. **`BackfillCoPresence`** — currently tested only as a side effect of `SettlePendingRequests`. The loop has 3 distinct concerns: (a) the `CoPresenceEnabled` kill switch short-circuit, (b) the weekday-skip + safety-multiplier bound, (c) the silent-error continuation on per-date failure. Each is real code. A direct test that seeds known past dates, calls `BackfillCoPresence`, and verifies the rows written makes the contract explicit.
4. **`EligibleSwapTargets`** — public, used by the swap form + the swap create eligibility check + the admin reassign target filter. The four conditions (active, not requester, not exempt, not on leave, not WFH) are independent; drift in any of them breaks the swap dropdown. A direct test with a 4-5 member fixture covers the matrix.
5. **`ResolveMemberName`** — public wrapper over `resolveMemberName`. Direct test pins: empty-id returns empty, missing-member returns empty, found-member returns the name.

**Tier 2 — pure helpers with no direct test (MEDIUM priority, all 4 must be filled):**

6. **`permanentWFHMemberIDs`** — pure helper. Direct test pins: empty slice → empty set, mix of permanent / non-permanent → only permanent kept.
7. **`memberIDsFromWFHRequests`** — pure helper. Direct test pins: empty input → empty set, mixed members → unique IDs.
8. **`countUniqueMembers`** — pure helper. Direct test pins: zero sets → 0, disjoint sets → sum, overlapping sets → unique.
9. **`denialReason`** — pure formatter. Direct test pins the exact string the dashboard / email shows. Drift here is a user-visible regression.

These nine tests are **preconditions** for the refactor. Without them, the file split could silently move a method that has no direct coverage, and a future bug in that method would only surface in production.

**Tier 3 — private helpers extracted for cyclomatic complexity:** all 17 are adequately covered transitively. They stay private and follow the methods they serve to the new files; no separate tests added.

## TDD discipline

Each step follows **red → green → refactor**:

1. **Red** — write a failing test that exercises the target behaviour at the boundary that matters.
2. **Green** — make it pass with the smallest possible change. Often, "make it pass" is a one-line `s.SomeMethod(...)` with no new logic, because the production code is already correct — the test just pins it.
3. **Refactor** — only after green: move code, rename, restructure. Tests guard the behaviour.

**No `go test -run` shortcuts.** Each new test is committed only after `go test ./internal/wfh/...` is green and `golangci-lint run` is clean for the package.

**No production-code change in a test commit.** A test commit only adds test files. A refactor commit only moves / renames code. This makes `git log -- internal/wfh/` read as a story: gaps filled first, then mechanical moves.

## Execution phases

The work is partitioned so each commit is independently revertable. Within a phase, each cluster is its own commit.

### Phase 0 — fill the test gaps (single commit per gap-cluster)

Commits, in order:

- **Commit P0.1**: `test(wfh): add direct unit tests for pure helpers`. Adds tests for `permanentWFHMemberIDs`, `memberIDsFromWFHRequests`, `countUniqueMembers`, `denialReason`. Pure helpers — tests live in `service_test.go`, no DB fixture needed. ~80 lines of test code.
- **Commit P0.2**: `test(wfh): add direct unit tests for MinOnsiteCount, IsEnabled`. Pure / policy methods. ~40 lines of test code.
- **Commit P0.3**: `test(wfh): add direct unit tests for EligibleSwapTargets, ResolveMemberName`. DB fixture tests. Reuse `setupWFHTestDB` and `seedPickerMember`. ~120 lines of test code.
- **Commit P0.4**: `test(wfh): add direct unit test for BackfillCoPresence`. DB fixture test. Seeds a team + past dates + a holiday + a leave row, calls `BackfillCoPresence`, asserts the co-presence rows. ~80 lines.

Each of P0.1–P0.4 runs `go test ./internal/wfh/... -v -run 'Test...' ` to confirm green. Then `go test ./...` to confirm no collateral.

### Phase 1 — mechanical file split (one commit per cluster)

**Order rationale**: lowest-dependency first (pure helpers and config), then shared infrastructure (notifier plumbing), then leaves (orchestrators that consume the shared infrastructure). The `Service` struct itself, the `NewService` constructor, and the notifier plumbing stay in `service.go` until the leaves are gone.

Each commit moves code only. No signature changes. No behaviour changes. The diff is `git diff --stat` is purely deletions from `service.go` and equivalent additions to the new file.

| Commit | New file | Methods moved | Approx LOC |
|---|---|---|---|
| **P1.1** | `service_config.go` | `LoadConfigFromEnv`, `defaultSettlementIntervalFromEnv`, `Config.Validate`, all `default*` consts, `hoursPerDay` const | ~150 |
| **P1.2** | `service_helpers.go` | `permanentWFHMemberIDs`, `memberIDsFromWFHRequests`, `countUniqueMembers`, `todayUTC`, `leaveMemberIDsForDate`, `pastDateGuard` | ~50 |
| **P1.3** | `service_notify.go` | `fireWFHStateChanged`, `fireWFHStateChangedWithReason`, `fireWFHStateChangedInternal`, `resolveMemberName`, `ResolveMemberName` | ~60 |
| **P1.4** | `service_quota.go` | `QuotaStatus` struct, `ComputePeriodBounds`, `GetQuotaStatus`, `GetQuotaStatusForDate`, `IsEnabled`, `CanWithdraw`, `MaxRequestDate`, `ValidateRequestDate`, `CheckQuota`, `MinOnsiteCount` | ~230 |
| **P1.5** | `service_purge.go` | `previousPeriodStart`, `IsPurgeEnabled`, `PurgePastPeriods`, `PurgePastPeriodsDryRun` | ~70 |
| **P1.6** | `service_settle.go` | `SettlePendingRequests`, `settleDate`, `settleAssignmentPass`, `prioritisePending`, `permanentWFHMemberIDs` (also goes to P1.2; OK to duplicate the import-only static helper if needed), `denialReason` | ~310 |
| **P1.7** | `service_copresence.go` | `WriteCoPresenceForPastDate`, `BackfillCoPresence`, `onSiteCohortIDs`, `writeCoPresencePairs`, the `coPresence*` and `backfill*` consts | ~210 |
| **P1.8** | `service_report.go` | `ReportToday`, `SignalOnSiteToday`, `SignalOnSiteOnDate`, `withdrawApprovedRowOnDate`, `reportTodayValidate`, `reportTodayReRead` | ~210 |
| **P1.9** | `service_mark.go` | `MarkWFH`, `markWFHValidateDate`, `markWFHValidateMember`, `markWFHBuildRequest`, `markWFHNotify` | ~110 |
| **P1.10** | `service_admin.go` | `AdminReassignWFH`, `adminReassignTargetOK`, `adminReassignNotify`, `adminReassignResultID` | ~110 |
| **P1.11** | `service_swap.go` | `EligibleSwapTargets`, `AutoCancelExpiredSwaps` | ~55 |

After P1.11 `service.go` contains only:
- `Service` struct, `NewService`, `SetNotifier`, `Config()` getter
- imports trimmed to whatever's still in use
- expected ~30 lines

**Conflict note**: `permanentWFHMemberIDs` is used by `settleDate` (P1.6) and by `service_picker.go` (already exists). Putting it in `service_helpers.go` (P1.2) is cleanest — it's a pure function shared by both. Same for `memberIDsFromWFHRequests` and `countUniqueMembers` (used by `settleDate` and `EligibleSwapTargets`).

**Conflict note**: `leaveMemberIDsForDate` is used by `EligibleSwapTargets` (P1.11) and by `onSiteCohortIDs` (P1.7). It also uses `database.GetLeaveByDate`. Put in `service_helpers.go`.

**Conflict note**: `pastDateGuard` is used by `WriteCoPresenceForPastDate` (P1.7) and by `AssignWFHForDate` in `service_picker.go`. Put in `service_helpers.go`.

**Conflict note**: `fireWFHStateChanged*` is used by `settleDate` (P1.6), `markWFHNotify` (P1.9), and `adminReassignNotify` (P1.10). Put in `service_notify.go`. Test stays in `service_test.go` (existing notifier tests cover it).

Each commit:
1. Create new file.
2. Move the named methods + their imports + their helpers.
3. Delete the moved methods from `service.go`.
4. `go build ./...` — confirms no missing-symbol errors.
5. `go test ./internal/wfh/... -count=1` — confirms zero behaviour change.
6. `golangci-lint run ./internal/wfh/...` — confirms lint clean (godoc comments preserved, imports tidy).

### Phase 2 — verification

After the split, run **before** opening the PR:

1. `go test ./... -race -count=1` — full suite, race detector, fresh. Must be green.
2. `go test ./... -cover -count=1` — confirm coverage of the moved methods did not drop.
3. `golangci-lint run --fix` — auto-fix what's possible.
4. `golangci-lint run ./...` — must be 0 issues.
5. `gofumpt -w .` — confirm formatting.
6. `git diff --stat main..HEAD -- internal/wfh/` — confirm `service.go` is ~30 lines, the new files are the listed sizes.
7. **Behavioural smoke check**: `./support-rota migrate status` to confirm the build is healthy; manually trace `SettlePendingRequests` from entry to verify call paths are unchanged. (The tests in P0 are the primary guard; this is paranoia.)
8. `git grep -n 's\.fireWFHStateChanged\|s\.resolveMemberName\|s\.leaveMemberIDsForDate\|s\.pastDateGuard\|s\.permanentWFHMemberIDs\|s\.memberIDsFromWFHRequests\|s\.countUniqueMembers\|s\.denialReason\|s\.todayUTC' internal/wfh/` — confirm no `service.go`-internal references to symbols that moved (catches accidental missed renames).

## Proposed final layout

```
internal/wfh/
├── service.go                  # Service struct, NewService, SetNotifier, Config()
│                               # ~30 lines
├── service_config.go           # Config, LoadConfigFromEnv, Validate, defaults
├── service_helpers.go          # permanentWFHMemberIDs, memberIDsFromWFHRequests,
│                               # countUniqueMembers, leaveMemberIDsForDate,
│                               # pastDateGuard, todayUTC
├── service_notify.go           # fireWFHStateChanged*, resolveMemberName, ResolveMemberName
├── service_quota.go            # QuotaStatus, ComputePeriodBounds, GetQuotaStatus*,
│                               # IsEnabled, MaxRequestDate, ValidateRequestDate,
│                               # CheckQuota, MinOnsiteCount, CanWithdraw
├── service_purge.go            # previousPeriodStart, IsPurgeEnabled, PurgePastPeriods*
├── service_settle.go           # SettlePendingRequests, settleDate, settleAssignmentPass,
│                               # prioritisePending, denialReason
├── service_copresence.go       # WriteCoPresenceForPastDate, BackfillCoPresence,
│                               # onSiteCohortIDs, writeCoPresencePairs
├── service_report.go           # ReportToday, SignalOnSiteToday, SignalOnSiteOnDate,
│                               # withdrawApprovedRowOnDate, reportTodayValidate,
│                               # reportTodayReRead
├── service_mark.go             # MarkWFH, markWFH* helpers
├── service_admin.go            # AdminReassignWFH, adminReassign* helpers
├── service_swap.go             # EligibleSwapTargets, AutoCancelExpiredSwaps
├── service_picker.go           # (unchanged)
├── scheduler.go                # (unchanged)
├── recurring_materializer.go   # (unchanged)
└── *_test.go                   # (unchanged; P0 tests added to service_test.go)
```

## Commit boundaries summary

| # | Commit | Type | Risk |
|---|---|---|---|
| P0.1 | test(wfh): direct tests for pure helpers | test-only | zero |
| P0.2 | test(wfh): direct tests for MinOnsiteCount, IsEnabled | test-only | zero |
| P0.3 | test(wfh): direct tests for EligibleSwapTargets, ResolveMemberName | test-only | zero |
| P0.4 | test(wfh): direct test for BackfillCoPresence | test-only | zero |
| P1.1 | refactor(wfh): split config into service_config.go | mechanical | very low (build + tests) |
| P1.2 | refactor(wfh): split pure helpers into service_helpers.go | mechanical | very low |
| P1.3 | refactor(wfh): split notifier plumbing into service_notify.go | mechanical | very low |
| P1.4 | refactor(wfh): split quota math into service_quota.go | mechanical | low |
| P1.5 | refactor(wfh): split purge into service_purge.go | mechanical | very low |
| P1.6 | refactor(wfh): split settlement into service_settle.go | mechanical | low |
| P1.7 | refactor(wfh): split co-presence into service_copresence.go | mechanical | low |
| P1.8 | refactor(wfh): split reporting into service_report.go | mechanical | low |
| P1.9 | refactor(wfh): split admin mark into service_mark.go | mechanical | very low |
| P1.10 | refactor(wfh): split admin reassign into service_admin.go | mechanical | very low |
| P1.11 | refactor(wfh): split swap helpers into service_swap.go | mechanical | very low |

Fifteen commits. Each is independently revertable. The first four are test-only; the next eleven are mechanical moves that the test suite proves preserve behaviour.

## Risks & mitigations

| Risk | Likelihood | Mitigation |
|---|---|---|
| Move accidentally drops a method or duplicates it | low | After each move: `go vet ./internal/wfh/...` catches duplicates; `go build ./...` catches missing refs. |
| Move changes receiver semantics (e.g. extracting a method to a free function would change `s.method` to `method(s)`) | low | Plan keeps every method as a `*Service` receiver. No type changes. |
| Move accidentally re-orders `s.cfg.Enabled && s.cfg.PurgeEnabled` (or any short-circuit policy) in `IsPurgeEnabled` | low | Direct tests cover both gates (already present). |
| Cyclop budget re-trips in the moved file (one of the orchestrators becomes too complex again) | low | If it does, the `//nolint:cyclop` annotation that already exists on `loadCurrentUserPresenceStatus` is the established pattern; **do not** re-extract more private helpers as part of this PR. Follow-up. |
| Import drift (a moved method uses a package that wasn't imported in the new file) | medium | Use `gofmt` after the move; `go build ./...` will fail with a clear message. |
| Test file references a moved symbol | low | All tests are in the same package (`package wfh`). Method moves don't change package-level visibility. |
| `go test ./internal/wfh/...` is faster than `go test ./...` — passing the package test is necessary but not sufficient | low | The P2 verification runs the full suite with `-race -count=1`. |
| Documentation drift (godoc comments move with their methods) | low | Each method's godoc is on the method itself; the move carries the comment. |
| Test fixtures (`testConfig`, `setupWFHTestDB`, `seedPickerMember`) end up in a moved file | low | Test files are not touched in Phase 1. Fixtures stay in `service_test.go`. |

## Completion criteria

The PR is ready when:

1. `git diff main..HEAD -- internal/wfh/service.go` shows the file reduced to ~30 lines.
2. The eleven new sibling files exist and are at the listed approximate LOC.
3. `go test ./... -race -count=1` is green.
4. `golangci-lint run ./...` is clean.
5. The P0 tests added in this PR still pass (no test was deleted).
6. No exported name was added, removed, or had its signature changed: `git diff main..HEAD -- internal/wfh/' | grep '^+func [A-Z]' | wc -l` is `0` (excluding godoc-only signatures).
7. `git log --oneline main..HEAD` shows the 15 commits in the listed order, conventional-commit formatted.

## Follow-ups deliberately NOT in scope

- Promote clusters to their own types (`QuotaCalculator`, `Settler`, `CoPresenceWriter`).
- Introduce interfaces for the picker / materializer adapters.
- Convert the `*Service` constructor into a `NewService(opts ...Option)` API.
- Move private helpers to a separate `internal/wfh/private` directory.

These are improvements the split may make natural. They are not part of this PR. If a follow-up is justified after the split lands, file a separate plan.