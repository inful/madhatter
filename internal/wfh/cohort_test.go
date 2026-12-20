package wfh

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedPickerLeave creates a leave row for the given member on
// the given date and applies the supplied status. The picker
// does not filter by leave status, so this helper exists to
// set the status explicitly for tests that pin the contract.
func seedPickerLeave(t *testing.T, ctx context.Context, db *database.DB, memberID, date, status string) {
	t.Helper()
	leaveID, err := db.CreateLeaveRecord(ctx, memberID, date, date, database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, db.UpdateLeaveStatus(ctx, leaveID, status))
}

// seedPickerWFH creates a WFH request and sets its status.
// Used to seed approved WFH rows for the Cohort test cases.
func seedPickerWFH(t *testing.T, ctx context.Context, db *database.DB, memberID, date, status string) {
	t.Helper()
	req, err := db.CreateWFHRequest(ctx, memberID, date)
	require.NoError(t, err)
	require.NoError(t, db.UpdateWFHRequestStatus(ctx, req.ID, status))
}

// cohortTestService is a tiny factory so every test gets a
// fresh Service bound to a fresh DB. The picker config is
// irrelevant for the Cohort tests (Cohort doesn't read
// cfg) but we use the pickerTestConfig so a test that
// later crosses into picker behavior doesn't have to
// rewire the config.
func cohortTestService(t *testing.T) (*Service, *database.DB, func()) {
	t.Helper()
	db, cleanup := setupWFHTestDB(t)
	svc := NewService(db, pickerTestConfig())
	return svc, db, cleanup
}

// TestNewCohort_BaseCase pins the trivial Cohort: 3 active
// members, no leave, no WFH, no permanent, no exempt.
// OnSite should equal All (3 members), SlotsUsed=0, and
// every projection's filter should let every member through.
func TestNewCohort_BaseCase(t *testing.T) {
	ctx := context.Background()
	svc, db, cleanup := cohortTestService(t)
	defer cleanup()

	alice := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	bob := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
	carol := seedPickerMember(t, ctx, db, "Carol", "carol@example.com")

	date := pickerFutureDate(t, 1)
	c, err := svc.NewCohort(ctx, date)
	require.NoError(t, err)

	assert.Equal(t, date, c.Date)
	assert.Len(t, c.All, 3)
	assert.Empty(t, c.OnLeave)
	assert.Empty(t, c.ApprovedWFH)
	assert.Empty(t, c.PermanentWFH)
	assert.Empty(t, c.Exempt)

	// OnSite: all 3, no exclusions.
	assert.Len(t, c.OnSite(), 3)
	assert.Len(t, c.OnSiteIDs(), 3)

	// SlotsUsed: no leave, no WFH → 0.
	assert.Equal(t, 0, c.SlotsUsed())

	// Candidates: all 3 (no exemptions, no leave, no WFH).
	assert.Len(t, c.Candidates(), 3)

	// EligibleSwapTargets for Alice: Bob, Carol (not Alice herself).
	targets := c.EligibleSwapTargets(alice)
	ids := memberIDs(targets)
	assert.ElementsMatch(t, []string{bob, carol}, ids)
}

// TestNewCohort_ExcludesInactiveMembers pins the active
// filter: IsActive=false members are not in c.All and
// therefore not in any projection.
func TestNewCohort_ExcludesInactiveMembers(t *testing.T) {
	ctx := context.Background()
	svc, db, cleanup := cohortTestService(t)
	defer cleanup()

	active := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	inactive := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
	// No public SetTeamMemberActive helper — flip via raw SQL.
	_, err := db.ExecContext(ctx, `UPDATE team_members SET is_active = 0 WHERE id = ?`, inactive)
	require.NoError(t, err)

	date := pickerFutureDate(t, 1)
	c, err := svc.NewCohort(ctx, date)
	require.NoError(t, err)

	assert.Len(t, c.All, 1, "only the active member should be in c.All")
	assert.Equal(t, active, c.All[0].ID)
	assert.Len(t, c.OnSite(), 1)
	assert.Equal(t, []string{active}, c.OnSiteIDs())
}

// TestNewCohort_LeaveRowsCountedRegardlessOfStatus pins the
// WFH service's view of "on leave": any leave row for the
// date counts, regardless of leave status. The dashboard's
// "confirmed leave" view (status in {pending, assigned}) is a
// different contract and is intentionally not modeled here.
func TestNewCohort_LeaveRowsCountedRegardlessOfStatus(t *testing.T) {
	ctx := context.Background()
	svc, db, cleanup := cohortTestService(t)
	defer cleanup()

	rejected := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	pending := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
	approved := seedPickerMember(t, ctx, db, "Carol", "carol@example.com")

	date := pickerFutureDate(t, 1)
	seedPickerLeave(t, ctx, db, rejected, date, "rejected")
	seedPickerLeave(t, ctx, db, pending, date, "pending")
	seedPickerLeave(t, ctx, db, approved, date, "approved")

	c, err := svc.NewCohort(ctx, date)
	require.NoError(t, err)

	assert.Len(t, c.OnLeave, 3, "every leave row counts in the WFH view")
	assert.Contains(t, c.OnLeave, rejected)
	assert.Contains(t, c.OnLeave, pending)
	assert.Contains(t, c.OnLeave, approved)
	assert.Equal(t, 3, c.SlotsUsed(), "SlotsUsed counts every member on leave once")
}

// TestNewCohort_PermanentWFHExcludedFromOnSite pins the
// permanent-WFH exclusion: a permanent-WFH member is in
// c.PermanentWFH and never in c.OnSite or c.Candidates.
func TestNewCohort_PermanentWFHExcludedFromOnSite(t *testing.T) {
	ctx := context.Background()
	svc, db, cleanup := cohortTestService(t)
	defer cleanup()

	alice := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	bob := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
	permanent := seedPickerMember(t, ctx, db, "Carol", "carol@example.com")
	require.NoError(t, db.SetTeamMemberPermanentWFH(ctx, permanent, true))

	date := pickerFutureDate(t, 1)
	c, err := svc.NewCohort(ctx, date)
	require.NoError(t, err)

	assert.Contains(t, c.PermanentWFH, permanent)
	assert.Len(t, c.OnSite(), 2, "permanent-WFH is excluded from OnSite")
	assert.ElementsMatch(t, []string{alice, bob}, c.OnSiteIDs())
	assert.Len(t, c.Candidates(), 2, "permanent-WFH is also excluded from picker candidates")
}

// TestNewCohort_ApprovedWFHExcludedFromOnSite pins the
// approved-WFH exclusion: a member with status=approved WFH
// for the date is in c.ApprovedWFH and excluded from
// c.OnSite, c.Candidates, and c.EligibleSwapTargets.
func TestNewCohort_ApprovedWFHExcludedFromOnSite(t *testing.T) {
	ctx := context.Background()
	svc, db, cleanup := cohortTestService(t)
	defer cleanup()

	alice := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	bob := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
	wfh := seedPickerMember(t, ctx, db, "Carol", "carol@example.com")
	date := pickerFutureDate(t, 1)
	seedPickerWFH(t, ctx, db, wfh, date, database.WFHStatusApproved)

	c, err := svc.NewCohort(ctx, date)
	require.NoError(t, err)

	assert.Contains(t, c.ApprovedWFH, wfh)
	assert.Len(t, c.OnSite(), 2, "approved WFH is excluded from OnSite")
	assert.ElementsMatch(t, []string{alice, bob}, c.OnSiteIDs())
	assert.Len(t, c.Candidates(), 2, "approved WFH is excluded from picker candidates")
	targets := c.EligibleSwapTargets(alice)
	assert.ElementsMatch(t, []string{bob}, memberIDs(targets),
		"approved WFH is excluded from swap targets")
}

// TestNewCohort_PendingWFHDoesNotExclude pins the
// settlement contract: a pending WFH hasn't settled yet, so
// the member isn't actually WFH today. They stay in OnSite.
// They do leave the picker's candidate pool: a row exists for
// the date, so the picker cannot insert one for them — it would
// collide with the existing row and the office would stay over
// cap.
func TestNewCohort_PendingWFHDoesNotExclude(t *testing.T) {
	ctx := context.Background()
	svc, db, cleanup := cohortTestService(t)
	defer cleanup()

	alice := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	bob := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
	pending := seedPickerMember(t, ctx, db, "Carol", "carol@example.com")
	date := pickerFutureDate(t, 1)
	seedPickerWFH(t, ctx, db, pending, date, database.WFHStatusPending)

	c, err := svc.NewCohort(ctx, date)
	require.NoError(t, err)

	assert.Empty(t, c.ApprovedWFH, "pending WFH is not in ApprovedWFH")
	assert.Len(t, c.OnSite(), 3, "pending WFH stays in OnSite until settlement")
	assert.ElementsMatch(t, []string{alice, bob, pending}, c.OnSiteIDs())
	assert.Contains(t, c.RequestedOn, pending,
		"a pending row still counts as 'this member has a row for the date'")
	assert.Len(t, c.Candidates(), 2,
		"a member with a row for the date cannot be a picker candidate")
}

// TestNewCohort_RecurringWFHMaterializedAsApproved pins the
// recurring materializer contract: a contractual recurring
// WFH day is realized as an approved wfh_requests row, so it
// excludes the member from OnSite just like a voluntary WFH.
func TestNewCohort_RecurringWFHMaterializedAsApproved(t *testing.T) {
	ctx := context.Background()
	svc, db, cleanup := cohortTestService(t)
	defer cleanup()

	alice := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	recurring := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
	date := pickerFutureDate(t, 1)
	// Simulate the materializer's output: a row with is_recurring=1
	// and status=approved. The public CreateApprovedRecurringWFHRequest
	// is what the materializer itself uses.
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, recurring, date, time.Now().UTC()))

	c, err := svc.NewCohort(ctx, date)
	require.NoError(t, err)

	assert.Contains(t, c.ApprovedWFH, recurring,
		"recurring-WFH materialized as approved must exclude from OnSite")
	assert.Len(t, c.OnSite(), 1)
	assert.ElementsMatch(t, []string{alice}, c.OnSiteIDs())
}

// TestNewCohort_EmptyTeam pins the degenerate case: no
// active members. All projections are empty, no error.
func TestNewCohort_EmptyTeam(t *testing.T) {
	ctx := context.Background()
	svc, _, cleanup := cohortTestService(t)
	defer cleanup()

	date := pickerFutureDate(t, 1)
	c, err := svc.NewCohort(ctx, date)
	require.NoError(t, err)

	assert.Empty(t, c.All)
	assert.Equal(t, 0, c.SlotsUsed())
	assert.Empty(t, c.OnSite())
	assert.Empty(t, c.OnSiteIDs())
	assert.Empty(t, c.Candidates())
	assert.Empty(t, c.EligibleSwapTargets("anyone"))
}

// TestCohort_SlotsUsed_LeaveAndWFHUnique pins the
// double-counting guard: a member with BOTH a leave row AND
// an approved WFH row for the date counts once, not twice.
// (In practice the leave subsystem and the WFH subsystem
// shouldn't overlap, but the SettlePendingRequests math
// uses SlotsUsed to subtract from availableSlots and a
// double-count would silently over-subtract.)
func TestCohort_SlotsUsed_LeaveAndWFHUnique(t *testing.T) {
	ctx := context.Background()
	svc, db, cleanup := cohortTestService(t)
	defer cleanup()

	overlap := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	leaveOnly := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
	wfhOnly := seedPickerMember(t, ctx, db, "Carol", "carol@example.com")
	date := pickerFutureDate(t, 1)

	seedPickerLeave(t, ctx, db, overlap, date, "assigned")
	seedPickerWFH(t, ctx, db, overlap, date, database.WFHStatusApproved)
	seedPickerLeave(t, ctx, db, leaveOnly, date, "assigned")
	seedPickerWFH(t, ctx, db, wfhOnly, date, database.WFHStatusApproved)

	c, err := svc.NewCohort(ctx, date)
	require.NoError(t, err)

	assert.Equal(t, 3, c.SlotsUsed(),
		"3 unique unavailable members (the overlap member counts once)")
}

// TestCohort_OnSiteIDs_MatchesOnSite pins the contract that
// the ID projection and the full-row projection agree on
// membership. Used by the co-presence writer, which only
// needs IDs, and the picker, which needs full rows.
func TestCohort_OnSiteIDs_MatchesOnSite(t *testing.T) {
	ctx := context.Background()
	svc, db, cleanup := cohortTestService(t)
	defer cleanup()

	seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
	perm := seedPickerMember(t, ctx, db, "Carol", "carol@example.com")
	require.NoError(t, db.SetTeamMemberPermanentWFH(ctx, perm, true))

	date := pickerFutureDate(t, 1)
	c, err := svc.NewCohort(ctx, date)
	require.NoError(t, err)

	rowIDs := memberIDs(c.OnSite())
	assert.ElementsMatch(t, rowIDs, c.OnSiteIDs(),
		"OnSite() and OnSiteIDs() must agree on membership")
}

// TestCohort_OnSiteIDsCapped_TruncatesAtN pins the
// co-presence cap behavior: the picker passes a small N
// (coPresenceCohortCap=3) to fit the SQL's fixed IN-list
// placeholder count. The projection truncates cleanly.
func TestCohort_OnSiteIDsCapped_TruncatesAtN(t *testing.T) {
	ctx := context.Background()
	svc, db, cleanup := cohortTestService(t)
	defer cleanup()

	for _, name := range []string{"Alice", "Bob", "Carol", "Dave", "Erin"} {
		seedPickerMember(t, ctx, db, name, name+"@example.com")
	}

	date := pickerFutureDate(t, 1)
	c, err := svc.NewCohort(ctx, date)
	require.NoError(t, err)

	full := c.OnSiteIDs()
	assert.Len(t, full, 5)

	capped := c.OnSiteIDsCapped(3)
	assert.Len(t, capped, 3, "cap=3 must return exactly 3 IDs")
	assert.Subset(t, full, capped, "capped IDs must be a prefix of the full list")
}

// TestCohort_PickerCohortIDs_PreservesCurrentBehavior pins the
// picker cohort contract used by the co-presence SQL filter:
// active - leave - permanent WFH (NOT subtract approved WFH).
// The approved-WFH members are intentionally part of the
// "could be on-site" cohort for co-presence scoring — the
// score is about long-term team connection, not today's exact
// on-site set. This is the contract the previous
// Service.pickerCohortIDs method implemented inline; preserving
// it here means the picker migration is behavior-identical.
func TestCohort_PickerCohortIDs_PreservesCurrentBehavior(t *testing.T) {
	ctx := context.Background()
	svc, db, cleanup := cohortTestService(t)
	defer cleanup()

	alice := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
	bob := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
	carol := seedPickerMember(t, ctx, db, "Carol", "carol@example.com")
	dave := seedPickerMember(t, ctx, db, "Dave", "dave@example.com")
	seedPickerMember(t, ctx, db, "Erin", "erin@example.com")
	permanent := seedPickerMember(t, ctx, db, "Frank", "frank@example.com")
	require.NoError(t, db.SetTeamMemberPermanentWFH(ctx, permanent, true))

	date := pickerFutureDate(t, 1)
	// Bob is approved WFH today; he must STILL appear in the
	// picker cohort because approved WFH is not subtracted
	// (different from OnSiteIDs, which DOES exclude approved WFH).
	seedPickerWFH(t, ctx, db, bob, date, database.WFHStatusApproved)
	// Carol is on leave; she must NOT appear.
	seedPickerLeave(t, ctx, db, carol, date, "assigned")

	c, err := svc.NewCohort(ctx, date)
	require.NoError(t, err)

	pickerCohort := c.PickerCohortIDs(3)
	assert.ElementsMatch(t, []string{alice, bob, dave}, pickerCohort,
		"picker cohort: active - leave - permanent (NOT subtract approved WFH), capped at 3")
	assert.NotContains(t, pickerCohort, carol, "on-leave members are excluded")
	assert.NotContains(t, pickerCohort, permanent, "permanent WFH members are excluded")
	assert.Len(t, pickerCohort, 3, "capped at 3")
}

// TestCohort_Candidates_FiltersByContract pins the picker
// candidate filter: active AND not permanent AND not exempt
// AND not on leave AND not approved WFH. Every clause is
// pinned by a subtest.
func TestCohort_Candidates_FiltersByContract(t *testing.T) {
	t.Run("excludes permanent WFH", func(t *testing.T) {
		ctx := context.Background()
		svc, db, cleanup := cohortTestService(t)
		defer cleanup()

		seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
		permanent := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
		require.NoError(t, db.SetTeamMemberPermanentWFH(ctx, permanent, true))

		date := pickerFutureDate(t, 1)
		c, err := svc.NewCohort(ctx, date)
		require.NoError(t, err)
		assert.Len(t, c.Candidates(), 1, "permanent WFH excluded from candidates")
	})

	t.Run("excludes exempt", func(t *testing.T) {
		ctx := context.Background()
		svc, db, cleanup := cohortTestService(t)
		defer cleanup()

		seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
		exempt := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
		require.NoError(t, db.SetTeamMemberExemptFromAssignment(ctx, exempt, true))

		date := pickerFutureDate(t, 1)
		c, err := svc.NewCohort(ctx, date)
		require.NoError(t, err)
		assert.Len(t, c.Candidates(), 1, "exempt member excluded from candidates")
	})

	t.Run("excludes on leave", func(t *testing.T) {
		ctx := context.Background()
		svc, db, cleanup := cohortTestService(t)
		defer cleanup()

		seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
		onLeave := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
		date := pickerFutureDate(t, 1)
		seedPickerLeave(t, ctx, db, onLeave, date, "assigned")

		c, err := svc.NewCohort(ctx, date)
		require.NoError(t, err)
		assert.Len(t, c.Candidates(), 1, "on-leave member excluded from candidates")
	})

	t.Run("excludes approved WFH", func(t *testing.T) {
		ctx := context.Background()
		svc, db, cleanup := cohortTestService(t)
		defer cleanup()

		seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
		wfh := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
		date := pickerFutureDate(t, 1)
		seedPickerWFH(t, ctx, db, wfh, date, database.WFHStatusApproved)

		c, err := svc.NewCohort(ctx, date)
		require.NoError(t, err)
		assert.Len(t, c.Candidates(), 1, "approved WFH excluded from candidates")
	})
}

// TestCohort_EligibleSwapTargets_FiltersByContract pins the
// swap dropdown filter: same as Candidates but ALSO excludes
// the requester. Pinned in subtests so a future regression
// is easy to localize.
func TestCohort_EligibleSwapTargets_FiltersByContract(t *testing.T) {
	t.Run("excludes requester", func(t *testing.T) {
		ctx := context.Background()
		svc, db, cleanup := cohortTestService(t)
		defer cleanup()

		alice := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
		seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
		seedPickerMember(t, ctx, db, "Carol", "carol@example.com")

		date := pickerFutureDate(t, 1)
		c, err := svc.NewCohort(ctx, date)
		require.NoError(t, err)

		targets := c.EligibleSwapTargets(alice)
		assert.Len(t, targets, 2, "Alice is not in her own swap-target list")
	})

	t.Run("excludes exempt", func(t *testing.T) {
		ctx := context.Background()
		svc, db, cleanup := cohortTestService(t)
		defer cleanup()

		alice := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
		bob := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
		exempt := seedPickerMember(t, ctx, db, "Carol", "carol@example.com")
		require.NoError(t, db.SetTeamMemberExemptFromAssignment(ctx, exempt, true))

		date := pickerFutureDate(t, 1)
		c, err := svc.NewCohort(ctx, date)
		require.NoError(t, err)

		targets := c.EligibleSwapTargets(alice)
		assert.ElementsMatch(t, []string{bob}, memberIDs(targets),
			"exempt member excluded from swap targets")
	})

	t.Run("excludes on leave", func(t *testing.T) {
		ctx := context.Background()
		svc, db, cleanup := cohortTestService(t)
		defer cleanup()

		alice := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
		bob := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
		onLeave := seedPickerMember(t, ctx, db, "Carol", "carol@example.com")
		date := pickerFutureDate(t, 1)
		seedPickerLeave(t, ctx, db, onLeave, date, "assigned")

		c, err := svc.NewCohort(ctx, date)
		require.NoError(t, err)

		targets := c.EligibleSwapTargets(alice)
		assert.ElementsMatch(t, []string{bob}, memberIDs(targets))
	})

	t.Run("excludes approved WFH", func(t *testing.T) {
		ctx := context.Background()
		svc, db, cleanup := cohortTestService(t)
		defer cleanup()

		alice := seedPickerMember(t, ctx, db, "Alice", "alice@example.com")
		bob := seedPickerMember(t, ctx, db, "Bob", "bob@example.com")
		wfh := seedPickerMember(t, ctx, db, "Carol", "carol@example.com")
		date := pickerFutureDate(t, 1)
		seedPickerWFH(t, ctx, db, wfh, date, database.WFHStatusApproved)

		c, err := svc.NewCohort(ctx, date)
		require.NoError(t, err)

		targets := c.EligibleSwapTargets(alice)
		assert.ElementsMatch(t, []string{bob}, memberIDs(targets))
	})
}

// memberIDs projects a slice of TeamMember to a slice of
// IDs for cleaner assertions. Used throughout this file
// instead of the test extracting IDs inline each time.
func memberIDs(members []database.TeamMember) []string {
	ids := make([]string, len(members))
	for i, m := range members {
		ids[i] = m.ID
	}
	return ids
}
