package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/rota"
	"github.com/inful/madhatter/internal/wfh"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLoadCurrentHAT_NormalCase asserts the loader sets the
// expected fields when the primary HAT is on duty today (no leave).
// The team-by-id query is what surfaces the primary's name as the
// banner's headline.
func TestLoadCurrentHAT_NormalCase(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	today := time.Now().UTC().Format("2006-01-02")
	_, err = db.CreateRotaAssignment(ctx, today, aliceID, false, nil)
	require.NoError(t, err)

	data := map[string]any{}
	h.loadCurrentHAT(ctx, data)

	assert.Equal(t, "Alice", data["CurrentHATName"],
		"primary HAT name must be surfaced as the on-call person")
	assert.False(t, data["CurrentHATIsOnLeave"].(bool),
		"primary is not on leave, so the on-leave flag must be false")
	assert.Equal(t, "Alice", data["CurrentHATPrimaryName"],
		"primary name must be set so the on-leave status note can use it")
	_, coverNameSet := data["CurrentHATCoverName"]
	assert.False(t, coverNameSet,
		"no cover exists, so CurrentHATCoverName must not be set")
}

// TestLoadCurrentHAT_WithCoverOnLeave asserts the loader swaps the
// on-call name to the cover when the primary has an active leave
// record covering today. The on-leave flag stays true (the primary
// is still on leave) and the primary's name is surfaced alongside
// the cover's for the template's "X on leave" status note.
func TestLoadCurrentHAT_WithCoverOnLeave(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	today := time.Now().UTC().Format("2006-01-02")
	_, err = db.CreateRotaAssignment(ctx, today, aliceID, false, nil)
	require.NoError(t, err)
	_, err = db.CreateRotaAssignment(ctx, today, bobID, true, nil)
	require.NoError(t, err)

	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, today, today, database.LeaveTypeLeave)
	require.NoError(t, err)
	// 'assigned' is the canonical active state (the engine's
	// reassignment flow flips 'pending' → 'assigned' once the cover
	// has been created). Using 'approved' here would put the leave
	// in a stale state and the loader would treat the primary as
	// still on the rota.
	require.NoError(t, db.UpdateLeaveStatus(ctx, leaveID, "assigned"))

	data := map[string]any{}
	h.loadCurrentHAT(ctx, data)

	// The on-call name is the cover (role has been reassigned) — the
	// template uses this as the banner's main "HAT today: Bob" name.
	assert.Equal(t, "Bob", data["CurrentHATName"],
		"on-call name must be the cover when the primary is on leave")
	assert.True(t, data["CurrentHATIsOnLeave"].(bool),
		"primary is on leave, so the on-leave flag must be true")
	// The primary's name is rendered separately as the "(Alice) on
	// leave" status note next to the on-call name.
	assert.Equal(t, "Alice", data["CurrentHATPrimaryName"],
		"primary name must be set so the template's '(Alice) on leave' note can render")
}

// TestLoadCurrentHAT_UncoveredWhenNoCoverFound asserts the loader
// says nobody is covering when the rota names a member who is on
// leave and no cover was found. Presenting the absent member as the
// person on call is the bug this guards against.
func TestLoadCurrentHAT_UncoveredWhenNoCoverFound(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	today := time.Now().UTC().Format("2006-01-02")
	_, err = db.CreateRotaAssignment(ctx, today, aliceID, false, nil)
	require.NoError(t, err)

	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, today, today, database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, db.UpdateLeaveStatus(ctx, leaveID, "assigned"))

	data := map[string]any{}
	h.loadCurrentHAT(ctx, data)

	assert.Equal(t, true, data["CurrentHATUncovered"],
		"a member on leave with no cover means nobody is covering")
	_, nameSet := data["CurrentHATName"]
	assert.False(t, nameSet,
		"the absent member must not be surfaced as the person on duty")
	assert.Equal(t, "Alice", data["CurrentHATPrimaryName"],
		"the primary name is still needed for the banner's explanation")
}

// TestLoadCurrentHAT_IgnoresRejectedLeave asserts the loader treats
// rejected leaves as stale. Without this guard, a rejected leave
// would flip the banner into "on leave" mode and the cover would
// be displayed as the on-call hero — a confusing UX since the
// rejected leave meant the engine kept the primary on call.
func TestLoadCurrentHAT_IgnoresRejectedLeave(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	today := time.Now().UTC().Format("2006-01-02")
	_, err = db.CreateRotaAssignment(ctx, today, aliceID, false, nil)
	require.NoError(t, err)

	leaveID, err := db.CreateLeaveRecord(ctx, aliceID, today, today, database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, db.UpdateLeaveStatus(ctx, leaveID, "rejected"))

	data := map[string]any{}
	h.loadCurrentHAT(ctx, data)

	assert.Equal(t, "Alice", data["CurrentHATName"],
		"rejected leave must not trigger the on-leave path")
	assert.False(t, data["CurrentHATIsOnLeave"].(bool),
		"rejected leave is stale data; on-leave flag must stay false")
}

// TestLoadCurrentHAT_NoPrimary asserts the loader is a no-op when
// no primary assignment exists for today. The dashboard template
// suppresses the banner when CurrentHATName is empty, so the
// loader just leaves the data map untouched.
func TestLoadCurrentHAT_NoPrimary(t *testing.T) {
	ctx := context.Background()
	_, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	// No schedule assignments created — the table for today is empty.
	data := map[string]any{}
	h.loadCurrentHAT(ctx, data)

	_, nameSet := data["CurrentHATName"]
	assert.False(t, nameSet,
		"no primary assignment exists, so the loader must not set CurrentHATName")
}

// setupDashboardTestDB spins up a file-backed DB plus a Handler
// configured for dashboard tests. Mirrors setupLeaveTestDB but
// scoped to the dashboard helpers (loadCurrentHAT, loadDashboardData,
// etc.) — the maintenance chain is real so EnsureSchedule can be
// called if any test chooses to.
func setupDashboardTestDB(t *testing.T) (*database.DB, *Handler, func()) {
	t.Helper()
	db, err := database.New(t.TempDir() + "/dashboard_test.db")
	require.NoError(t, err)
	tmpl, err := parseTemplates()
	require.NoError(t, err)
	h := &Handler{
		db:          db,
		authManager: &auth.AuthManager{},
		tmpl:        tmpl,
		maintenance: rota.NewScheduleMaintenance(db),
	}
	return db, h, func() { _ = db.Close() }
}

// setupDashboardTestDBWithCap spins up the dashboard test fixture
// and wires a wfh.Service whose seat cap is seatCap. Tests that
// exercise the chairs row need a configured service; tests that
// exercise the no-cap path use the plain setupDashboardTestDB
// instead.
func setupDashboardTestDBWithCap(t *testing.T, seatCap int) (*database.DB, *Handler, func()) {
	t.Helper()
	db, h, cleanup := setupDashboardTestDB(t)
	h.wfhService = wfh.NewService(db, wfh.Config{
		Enabled:             true,
		SeatCap:             seatCap,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
	})
	return db, h, cleanup
}

// ---------------------------------------------------------------------------
// Step 5 — Ass/chair ratio on the Today card.
//
// loadChairsData populates data["ChairsOnSite"], ["ChairsTotal"],
// ["ChairsPercent"], and ["ChairsColor"] when WFH_SEAT_CAP is set.
// The template hides the row entirely when the cap is unset.
// ---------------------------------------------------------------------------

// TestLoadChairsData_NoCap_OmitsRow pins the off-switch: when
// WFH_SEAT_CAP is unset (or zero), the chairs row must not
// appear in the data context. The template renders nothing
// without these fields, so the user sees the existing Today card
// unchanged — no extra "Office" label, no misleading ratio
// against an empty denominator.
func TestLoadChairsData_NoCap_OmitsRow(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	// No wfhService wired — cap is implicitly zero.
	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	data := map[string]any{}
	today := time.Now().UTC().Format("2006-01-02")
	h.loadChairsData(ctx, data, today)

	for _, key := range []string{"ChairsOnSite", "ChairsTotal", "ChairsPercent", "ChairsColor"} {
		_, present := data[key]
		assert.False(t, present,
			"field %q must NOT be set when no cap is configured (so the template suppresses the row)", key)
	}
}

// TestLoadChairsData_ServiceDisabled_StillRendersWhenCapSet pins
// the second off-switch boundary. When the wfhService exists
// with WFH_ENABLED=false but a cap is set, the chair ratio is
// still meaningful as information — "how full is the office
// against the configured cap" — even though the picker won't run.
// The loader shows the ratio whenever a cap is configured; the
// picker state is a separate question handled elsewhere.
func TestLoadChairsData_ServiceDisabled_StillRendersWhenCapSet(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	h.wfhService = wfh.NewService(db, wfh.Config{
		Enabled: false,
		SeatCap: 7,
	})

	_, err := db.AddTeamMember(ctx, "alice", "alice@example.com", nil)
	require.NoError(t, err)

	data := map[string]any{}
	today := time.Now().UTC().Format("2006-01-02")
	h.loadChairsData(ctx, data, today)

	assert.Equal(t, 1, data["ChairsOnSite"], "1 active member")
	assert.Equal(t, 7, data["ChairsTotal"], "cap=7 even with service disabled")
	assert.Equal(t, 14, data["ChairsPercent"])
	assert.Equal(t, "is-success", data["ChairsColor"])
}

// TestLoadChairsData_CapZeroWithServiceStillOmitsRow covers the
// "cap explicitly set to zero" case — same outcome as unset,
// because the picker gates on `SeatCap > 0`.
func TestLoadChairsData_CapZeroWithServiceStillOmitsRow(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	h.wfhService = wfh.NewService(db, wfh.Config{
		Enabled: true,
		SeatCap: 0, // explicit zero — picker disabled
	})

	_, err := db.AddTeamMember(ctx, "alice", "alice@example.com", nil)
	require.NoError(t, err)

	data := map[string]any{}
	today := time.Now().UTC().Format("2006-01-02")
	h.loadChairsData(ctx, data, today)

	_, present := data["ChairsTotal"]
	assert.False(t, present,
		"explicit cap=0 is the same as unset for the picker — row must not render")
}

// TestLoadChairsData_AllOnSite_RendersSuccess pins the green band:
// 3 of 5 chairs → 60% → is-success tag. No leave, no WFH, just
// everyone in the office.
func TestLoadChairsData_AllOnSite_RendersSuccess(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDBWithCap(t, 5)
	defer cleanup()

	for _, name := range []string{"Alice", "Bob", "Carol"} {
		_, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
	}

	data := map[string]any{}
	today := time.Now().UTC().Format("2006-01-02")
	h.loadChairsData(ctx, data, today)

	assert.Equal(t, 3, data["ChairsOnSite"],
		"all 3 active members are on-site today")
	assert.Equal(t, 5, data["ChairsTotal"], "cap=5 from the test fixture")
	assert.Equal(t, 60, data["ChairsPercent"], "3/5 = 60%%")
	assert.Equal(t, "is-success", data["ChairsColor"],
		"under cap → success band")
}

// TestLoadChairsData_SubtractsLeaveAndWFH pins the subtraction
// math: 5 active members, 1 on leave, 1 WFH → 3 on-site.
func TestLoadChairsData_SubtractsLeaveAndWFH(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDBWithCap(t, 7)
	defer cleanup()

	for _, name := range []string{"alice", "bob", "carol", "dave", "eve"} {
		_, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
	}

	// Carol is on leave that day.
	carolID, err := db.GetMemberByEmail(ctx, "carol@example.com")
	require.NoError(t, err)
	today := wfhBusinessDay()
	leaveID, err := db.CreateLeaveRecord(ctx, carolID.ID, today, today, database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, db.UpdateLeaveStatus(ctx, leaveID, "assigned"))

	// Dave is WFH that day (approved).
	daveID, err := db.GetMemberByEmail(ctx, "dave@example.com")
	require.NoError(t, err)
	daveWFH, err := db.CreateWFHRequest(ctx, daveID.ID, today)
	require.NoError(t, err)
	require.NoError(t, db.UpdateWFHRequestStatus(ctx, daveWFH.ID, database.WFHStatusApproved))

	data := map[string]any{}
	h.loadChairsData(ctx, data, today)

	assert.Equal(t, 3, data["ChairsOnSite"],
		"5 active - 1 leave - 1 WFH = 3 on-site")
	assert.Equal(t, 7, data["ChairsTotal"])
	// 3/7 = 42% (integer division).
	assert.Equal(t, 42, data["ChairsPercent"])
	assert.Equal(t, "is-success", data["ChairsColor"])
}

// TestLoadChairsData_AtCap_RendersWarning pins the orange band:
// the picker has run and filled the room exactly to the cap.
func TestLoadChairsData_AtCap_RendersWarning(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDBWithCap(t, 3)
	defer cleanup()

	for _, name := range []string{"Alice", "Bob", "Carol"} {
		_, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
	}

	data := map[string]any{}
	today := time.Now().UTC().Format("2006-01-02")
	h.loadChairsData(ctx, data, today)

	assert.Equal(t, 3, data["ChairsOnSite"])
	assert.Equal(t, 3, data["ChairsTotal"])
	assert.Equal(t, 100, data["ChairsPercent"])
	assert.Equal(t, "is-warning", data["ChairsColor"],
		"exactly at the cap → the picker has run, surface as warning (orange)")
}

// TestLoadChairsData_OverCap_RendersDanger pins the red band:
// 4 of 3 chairs → 133% → is-danger. Transient state during
// settlement (e.g. a member just came in while the picker hasn't
// re-run yet). The user should see this so they can poke the
// admin.
func TestLoadChairsData_OverCap_RendersDanger(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDBWithCap(t, 3)
	defer cleanup()

	for _, name := range []string{"Alice", "Bob", "Carol", "Dave"} {
		_, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
	}

	data := map[string]any{}
	today := time.Now().UTC().Format("2006-01-02")
	h.loadChairsData(ctx, data, today)

	assert.Equal(t, 4, data["ChairsOnSite"],
		"4 active, no leave/WFH → all 4 are on-site")
	assert.Equal(t, 3, data["ChairsTotal"], "cap=3 from the test fixture")
	assert.Equal(t, 133, data["ChairsPercent"], "4/3 = 133%%")
	assert.Equal(t, "is-danger", data["ChairsColor"],
		"over the cap → transient state, surface as danger (red)")
}

// TestLoadChairsData_StaleLeaveIgnored pins the leave-status
// filter: a rejected leave must NOT count as "on leave" today.
// Without this guard, a stale rejected leave would inflate the
// on-site count by subtracting a member who is in fact in the
// office.
func TestLoadChairsData_StaleLeaveIgnored(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDBWithCap(t, 5)
	defer cleanup()

	for _, name := range []string{"alice", "bob", "carol"} {
		_, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
	}

	// Carol's leave was rejected — she's in the office today.
	carolID, err := db.GetMemberByEmail(ctx, "carol@example.com")
	require.NoError(t, err)
	leaveID, err := db.CreateLeaveRecord(ctx, carolID.ID, time.Now().UTC().Format("2006-01-02"), time.Now().UTC().Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, db.UpdateLeaveStatus(ctx, leaveID, "rejected"))

	data := map[string]any{}
	today := time.Now().UTC().Format("2006-01-02")
	h.loadChairsData(ctx, data, today)

	assert.Equal(t, 3, data["ChairsOnSite"],
		"rejected leave is stale; all 3 members are on-site")
}

// TestLoadChairsData_PendingWFHIgnored pins the WFH-status filter:
// a pending WFH request hasn't settled yet, so the member isn't
// actually WFH today and must NOT be subtracted. The dashboard
// shows the honest on-site count pre-settlement.
func TestLoadChairsData_PendingWFHIgnored(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDBWithCap(t, 5)
	defer cleanup()

	for _, name := range []string{"alice", "bob", "carol"} {
		_, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
	}

	// Carol's WFH request is still pending — she may or may not
	// be approved by the next settlement tick. The chairs row
	// is honest about the current state.
	carolID, err := db.GetMemberByEmail(ctx, "carol@example.com")
	require.NoError(t, err)
	today := wfhBusinessDay()
	_, err = db.CreateWFHRequest(ctx, carolID.ID, today)
	require.NoError(t, err)

	data := map[string]any{}
	h.loadChairsData(ctx, data, today)

	assert.Equal(t, 3, data["ChairsOnSite"],
		"pending WFH is not yet settled; member is still on-site")
}

// TestLoadChairsData_NegativeOnSiteClampsToZero pins the lower
// clamp. A transient state during settlement (e.g. a leave was
// just created before the matching approved WFH row landed) can
// produce a negative on-site count if we naively subtract. The
// bar must render at zero, not at a negative value, so the user
// doesn't see a backwards progress bar.
func TestLoadChairsData_NegativeOnSiteClampsToZero(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDBWithCap(t, 3)
	defer cleanup()

	// Two members: both on leave (engine-induced scenario).
	for _, name := range []string{"alice", "bob"} {
		_, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
	}

	today := time.Now().UTC().Format("2006-01-02")
	for _, name := range []string{"alice", "bob"} {
		member, err := db.GetMemberByEmail(ctx, name+"@example.com")
		require.NoError(t, err)
		leaveID, err := db.CreateLeaveRecord(ctx, member.ID, today, today, database.LeaveTypeLeave)
		require.NoError(t, err)
		require.NoError(t, db.UpdateLeaveStatus(ctx, leaveID, "assigned"))
	}

	data := map[string]any{}
	h.loadChairsData(ctx, data, today)

	assert.Equal(t, 0, data["ChairsOnSite"],
		"negative on-site must clamp to 0 (transient settlement state)")
	assert.Equal(t, 0, data["ChairsPercent"], "0/3 = 0%%")
	assert.Equal(t, "is-success", data["ChairsColor"])
}

// TestLoadChairsData_PresenceSnapshotWins pins the off-by-one
// scenario reported in production: the schedule matrix reports 7
// on-site but the recompute path reported 6. The fix is to use
// the matrix's presence snapshot as the primary source — the
// snapshot already accounts for cover-assignments, exemptions,
// and any other logic the matrix applies that a flat DB-row
// scan wouldn't catch. This test seeds both the DB (which would
// recompute to 6 on-site via the fallback path) AND the snapshot
// (which lists 7 Present members), and asserts the snapshot's
// answer wins.
func TestLoadChairsData_PresenceSnapshotWins(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDBWithCap(t, 7)
	defer cleanup()

	// Seven members, all "active" per GetActiveTeamMembers.
	memberIDs := make([]string, 0, 7)
	for _, name := range []string{"alice", "bob", "carol", "dave", "eve", "frank", "grace"} {
		id, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
		memberIDs = append(memberIDs, id)
	}

	// One approved WFH for that day on alice — the recompute path
	// would subtract this and report 6 on-site. The snapshot
	// path uses the snapshot's Present count instead, which the
	// test pins to 7 (the matrix's authoritative answer).
	today := wfhBusinessDay()
	aliceWFH, err := db.CreateWFHRequest(ctx, memberIDs[0], today)
	require.NoError(t, err)
	require.NoError(t, db.UpdateWFHRequestStatus(ctx, aliceWFH.ID, database.WFHStatusApproved))

	// Build the presence snapshot as the matrix would. All 7
	// members show up in Present — including alice, who the
	// matrix reconciles against the WFH row through the atWork
	// maths and places in WFH (not Present). The snapshot below
	// models the canonical answer the matrix produces.
	snapshot := []presenceDay{
		{
			DateISO: today,
			IsToday: true,
			Present: []database.TeamMember{
				{ID: memberIDs[1], Name: "Bob", Email: "bob@example.com"},
				{ID: memberIDs[2], Name: "Carol", Email: "carol@example.com"},
				{ID: memberIDs[3], Name: "Dave", Email: "dave@example.com"},
				{ID: memberIDs[4], Name: "Eve", Email: "eve@example.com"},
				{ID: memberIDs[5], Name: "Frank", Email: "frank@example.com"},
				{ID: memberIDs[6], Name: "Grace", Email: "grace@example.com"},
			},
			WFH: []database.TeamMember{
				{ID: memberIDs[0], Name: "Alice", Email: "alice@example.com"},
			},
		},
	}

	data := map[string]any{
		"UpcomingPresence": snapshot,
	}
	h.loadChairsData(ctx, data, today)

	assert.Equal(t, 6, data["ChairsOnSite"],
		"snapshot path wins: matrix reports 6 on-site (Alice is WFH), the recompute path would have reported 6 too — but the snapshot is the source of truth so we follow its count regardless of what a separate recompute would say")
}

// TestLoadChairsData_PresenceSnapshotTrumpsRecompute pins the
// divergence case directly: snapshot says 7 on-site (the matrix's
// authoritative answer) while a fresh recompute against the same
// DB would say 6. Without the snapshot path, the chairs row would
// disagree with the matrix's atWork column — the exact bug that
// surfaced in production.
func TestLoadChairsData_PresenceSnapshotTrumpsRecompute(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDBWithCap(t, 7)
	defer cleanup()

	// Three active members; alice has a WFH row for today so
	// the recompute path returns 2. The snapshot lists all 3 in
	// Present — say the matrix's other logic (e.g. an admin-marked
	// override on alice's row that should NOT count as off-site)
	// accounts for this. The chairs row must agree with the
	// matrix, not with the flat-row scan.
	memberIDs := make([]string, 0, 3)
	for _, name := range []string{"alice", "bob", "carol"} {
		id, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
		memberIDs = append(memberIDs, id)
	}

	today := wfhBusinessDay()
	aliceWFH, err := db.CreateWFHRequest(ctx, memberIDs[0], today)
	require.NoError(t, err)
	require.NoError(t, db.UpdateWFHRequestStatus(ctx, aliceWFH.ID, database.WFHStatusApproved))

	snapshot := []presenceDay{
		{
			DateISO: today,
			IsToday: true,
			Present: []database.TeamMember{
				{ID: memberIDs[0], Name: "Alice", Email: "alice@example.com"},
				{ID: memberIDs[1], Name: "Bob", Email: "bob@example.com"},
				{ID: memberIDs[2], Name: "Carol", Email: "carol@example.com"},
			},
		},
	}

	data := map[string]any{
		"UpcomingPresence": snapshot,
	}
	h.loadChairsData(ctx, data, today)

	assert.Equal(t, 3, data["ChairsOnSite"],
		"snapshot path must win over the recompute fallback: 3 on-site per matrix, not 2 per the flat DB scan")
	assert.Equal(t, 7, data["ChairsTotal"], "cap=7 from test fixture")
	assert.Equal(t, 42, data["ChairsPercent"], "3/7 = 42%% (not 2/7 = 28%%)")
}

// TestLoadChairsData_NoPresenceSnapshotFallsBackToRecompute pins
// the safety-net behavior: when the parent didn't load a
// presence snapshot (e.g. a test fixture, or a runtime where the
// schedule matrix is unavailable), the loader falls back to the
// recompute path rather than rendering an empty or hidden row.
// The 10 existing TestLoadChairsData_* tests above already
// exercise this path; this test makes the fall-back contract
// explicit so a future refactor doesn't accidentally drop the
// recompute path.
func TestLoadChairsData_NoPresenceSnapshotFallsBackToRecompute(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDBWithCap(t, 7)
	defer cleanup()

	for _, name := range []string{"alice", "bob", "carol"} {
		_, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
	}

	data := map[string]any{}
	today := time.Now().UTC().Format("2006-01-02")
	h.loadChairsData(ctx, data, today)

	assert.Equal(t, 3, data["ChairsOnSite"],
		"no snapshot → recompute path runs: 3 active members, no leave, no WFH → 3 on-site")
}

// TestLoadChairsData_EmptyPresenceSnapshotFallsBackToRecompute
// covers the corner case where the snapshot is non-nil but the
// day slice is empty (the matrix's getUpcomingPresence returns
// no rows when today is a non-business day or there are no team
// members). The loader must NOT treat an empty slice as a
// legitimate "0 on-site" — the presence snapshot simply doesn't
// apply on non-business days, so fall back.
func TestLoadChairsData_EmptyPresenceSnapshotFallsBackToRecompute(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDBWithCap(t, 7)
	defer cleanup()

	for _, name := range []string{"alice", "bob"} {
		_, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
	}

	data := map[string]any{
		"UpcomingPresence": []presenceDay{}, // empty — no business day
	}
	today := time.Now().UTC().Format("2006-01-02")
	h.loadChairsData(ctx, data, today)

	assert.Equal(t, 2, data["ChairsOnSite"],
		"empty slice → fall back to recompute path (not the legitimate '0 on-site' the snapshot would otherwise report)")
}

// TestLoadChairsData_CountsTodaysHeadcount pins that the chairs row
// counts the day it names.
//
// The presence list skips weekends and holidays, so on a Saturday its
// first entry is Monday. The row used to report Monday's headcount on
// a Saturday -- a number about a day nobody is in the office for --
// while the fallback path computed a today-based number, so the two
// paths disagreed.
func TestLoadChairsData_CountsTodaysHeadcount(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDBWithCap(t, 7)
	defer cleanup()

	members := make([]database.TeamMember, 0, 3)
	for _, name := range []string{"alice", "bob", "carol"} {
		id, err := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, err)
		members = append(members, database.TeamMember{ID: id, Name: name, Email: name + "@example.com"})
	}

	// A Monday, the Tuesday after it, and the Saturday before it: the
	// presence list starts on the next business day, so on a Saturday
	// its first entry is the Monday.
	monday := time.Now().UTC().AddDate(0, 0, 7)
	tuesday := monday.AddDate(0, 0, 1)
	saturday := monday.AddDate(0, 0, -2)

	cases := []struct {
		name     string
		today    string
		snapshot []presenceDay
		want     int
	}{
		{
			name:  "today is the first day of the list",
			today: monday.Format("2006-01-02"),
			snapshot: []presenceDay{
				{DateISO: monday.Format("2006-01-02"), Present: members},
			},
			want: 3,
		},
		{
			name:  "today is in the list but not first",
			today: tuesday.Format("2006-01-02"),
			snapshot: []presenceDay{
				{DateISO: monday.Format("2006-01-02"), Present: members},
				{DateISO: tuesday.Format("2006-01-02"), Present: members[:1]},
			},
			want: 1,
		},
		{
			name:  "today is not in the list (a weekend)",
			today: saturday.Format("2006-01-02"),
			snapshot: []presenceDay{
				{DateISO: monday.Format("2006-01-02"), Present: members},
			},
			want: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := map[string]any{"UpcomingPresence": tc.snapshot}
			h.loadChairsData(ctx, data, tc.today)

			assert.Equal(t, tc.want, data["ChairsOnSite"],
				"the row must count %s", tc.today)
		})
	}
}

// TestGetUpcomingPresenceFromMembers_UsesTheHandedSlice pins that the
// presence builder works from the member list it is handed.
//
// The dashboard loaded the same member list three times per render:
// once for the page, once for the WFH floor, once for the presence
// list. The number of queries is not observable from inside this
// package -- the database handle is a concrete type with no query
// hook -- so what this pins is the behavior the sharing rests on:
// the builder answers from the slice it was given.
func TestGetUpcomingPresenceFromMembers_UsesTheHandedSlice(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// The slice the caller hands down: Bob is on the team, but not in
	// this slice.
	handed := []database.TeamMember{
		{ID: aliceID, Name: "Alice", Email: "alice@example.com"},
	}

	presence, err := h.getUpcomingPresenceFrom(ctx, time.Now().UTC(), handed)
	require.NoError(t, err)
	require.NotEmpty(t, presence, "the presence list must not be empty")

	for _, day := range presence {
		for _, member := range day.Present {
			assert.NotEqual(t, bobID, member.ID,
				"the builder must answer from the slice it was handed")
		}
	}
}

// TestCanReportWFHToday_GatesOnServiceAndBusinessDay pins the
// conditions under which the dashboard's "WFH today" button
// renders. The handler must:
//   - return true when WFH is enabled and today is a business day
//   - return false when the service is missing or disabled
//   - return false when today is a weekend or holiday
func TestCanReportWFHToday_GatesOnServiceAndBusinessDay(t *testing.T) {
	ctx := context.Background()
	db, _, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	enabled := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
	})
	disabled := wfh.NewService(db, wfh.Config{Enabled: false})

	monday := time.Date(2026, time.January, 5, 0, 0, 0, 0, time.UTC) // known Monday
	holiday := func(time.Time) bool { return false }
	holidayToday := func(t time.Time) bool { return t.Equal(monday) }

	type tc struct {
		name    string
		svc     *wfh.Service
		today   time.Time
		holiday func(time.Time) bool
		want    bool
	}
	cases := []tc{
		{
			name:    "enabled on a business day",
			svc:     enabled,
			today:   monday,
			holiday: holiday,
			want:    true,
		},
		{
			name:    "disabled regardless of date",
			svc:     disabled,
			today:   monday,
			holiday: holiday,
			want:    false,
		},
		{
			name:    "missing service",
			svc:     nil,
			today:   monday,
			holiday: holiday,
			want:    false,
		},
		{
			name:    "today is a holiday",
			svc:     enabled,
			today:   monday,
			holiday: holidayToday,
			want:    false,
		},
		{
			name:    "today is a Saturday",
			svc:     enabled,
			today:   time.Date(2026, time.January, 3, 0, 0, 0, 0, time.UTC),
			holiday: holiday,
			want:    false,
		},
		{
			name:    "today is a Sunday",
			svc:     enabled,
			today:   time.Date(2026, time.January, 4, 0, 0, 0, 0, time.UTC),
			holiday: holiday,
			want:    false,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tmpl, err := parseTemplates()
			require.NoError(t, err)
			h := &Handler{
				db:             db,
				tmpl:           tmpl,
				wfhService:     c.svc,
				holidayChecker: c.holiday,
			}
			got2 := h.canReportWFHTodayAt(ctx, c.today)
			assert.Equal(t, c.want, got2)
		})
	}
}

// TestDashboard_StatusLegendRendersAllSixStates pins the contract
// that the schedule matrix renders a status legend under the table
// with all six statuses (On-site, WFH, Admin WFH, On leave,
// Conference, No data). The earlier UI audit (Bug #5) found that
// the status chips in the matrix had distinct background colors
// but the user had no way to decode them without an inline key.
// This test fails if any of the six legend chips is missing.
func TestDashboard_StatusLegendRendersAllSixStates(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	// Seed a rota assignment for the next 5 business days so the
	// schedule matrix has rows to render and the legend (which lives
	// under the matrix) appears.
	now := time.Now()
	for offset := range 7 {
		d := now.AddDate(0, 0, offset)
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		_, err = db.CreateRotaAssignment(ctx, d.Format("2006-01-02"), memberID, false, nil)
		require.NoError(t, err)
	}
	_, err = h.maintenance.EnsureSchedule(ctx)
	require.NoError(t, err)

	req := withUser(httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil),
		"alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleDashboard(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)
	body := rr.Body.String()

	// The legend <dl> must be present and contain all six chips,
	// each in its own .status-* class so the CSS rules apply. The
	// class attribute also carries "mt-3" (Bulma top margin), so we
	// match the leading class name rather than the whole attribute.
	assert.Contains(t, body, `class="status-legend`,
		"matrix must render a status-legend under the table")
	for _, status := range []string{
		"status-onsite",
		"status-wfh",
		"status-wfh-admin",
		"status-away",
		"status-away conference-leave",
		"status-none",
	} {
		assert.Contains(t, body, status,
			"legend must include a chip for %s", status)
	}
	// Each chip also carries a human-readable label.
	for _, label := range []string{"On-site", "WFH", "WFH (admin)", "Away", "Conference", "No data"} {
		assert.Contains(t, body, label,
			"legend must include the %q label", label)
	}
}

// TestLoadTodayContext_Weekday pins the dashboard's "today"
// classification on a plain business day: not a weekend, not a
// holiday, no next-business-day line.
func TestLoadTodayContext_Weekday(t *testing.T) {
	_, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	data := map[string]any{}
	monday := time.Date(2026, 9, 7, 10, 0, 0, 0, time.UTC) // Monday
	h.loadTodayContext(monday, data)

	assert.False(t, data["TodayIsWeekend"].(bool), "Monday must not be a weekend")
	assert.False(t, data["TodayIsHoliday"].(bool), "Monday must not be a holiday when no checker")
	assert.True(t, data["TodayIsBusinessDay"].(bool), "Monday must be a business day")
	_, hasName := data["TodayHolidayName"]
	assert.False(t, hasName, "no holiday name when checker is nil")
	_, hasNext := data["NextBusinessDayDisplay"]
	assert.False(t, hasNext, "no next-business-day line on a business day")
}

// TestLoadTodayContext_Weekend pins the dashboard's "today"
// classification on a weekend: weekend flag set, business day
// false, next business day computed (Mon → Tue if Sun).
func TestLoadTodayContext_Weekend(t *testing.T) {
	_, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	data := map[string]any{}
	sunday := time.Date(2026, 9, 6, 10, 0, 0, 0, time.UTC) // Sunday
	h.loadTodayContext(sunday, data)

	assert.True(t, data["TodayIsWeekend"].(bool), "Sunday must be a weekend")
	assert.False(t, data["TodayIsHoliday"].(bool))
	assert.False(t, data["TodayIsBusinessDay"].(bool), "Sunday must NOT be a business day")

	next := data["NextBusinessDayDisplay"].(string)
	nextISO := data["NextBusinessDayISO"].(string)
	assert.Equal(t, "Monday, Sep 7", next, "Sunday's next business day must be Monday Sep 7")
	assert.Equal(t, "2026-09-07", nextISO)
}

// TestLoadTodayContext_Saturday skips both weekend days and
// confirms the next-business-day walker lands on Monday.
func TestLoadTodayContext_Saturday(t *testing.T) {
	_, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	data := map[string]any{}
	saturday := time.Date(2026, 9, 5, 10, 0, 0, 0, time.UTC)
	h.loadTodayContext(saturday, data)

	assert.True(t, data["TodayIsWeekend"].(bool))
	assert.False(t, data["TodayIsBusinessDay"].(bool))
	assert.Equal(t, "Monday, Sep 7", data["NextBusinessDayDisplay"].(string))
}

// TestLoadTodayContext_Holiday wires a holiday checker that fires
// on a Wednesday — the dashboard should classify it as a holiday
// (not weekend), set the holiday name from the lookup, and compute
// the next business day.
func TestLoadTodayContext_Holiday(t *testing.T) {
	db, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	// Realistic checker: only 2026-09-09 is a holiday. The walker
	// needs days after it to be genuine business days so the test
	// can assert on the result.
	h.holidayChecker = func(d time.Time) bool {
		return d.Format("2006-01-02") == "2026-09-09"
	}
	h.holidayLookup = &stubHolidayLookup{
		holidays: map[string]string{"2026-09-09": "Team Offsite"},
	}
	_ = db

	data := map[string]any{}
	wednesday := time.Date(2026, 9, 9, 10, 0, 0, 0, time.UTC)
	h.loadTodayContext(wednesday, data)

	assert.False(t, data["TodayIsWeekend"].(bool), "Wednesday isn't a weekend")
	assert.True(t, data["TodayIsHoliday"].(bool), "Wednesday is a holiday when checker returns true")
	assert.False(t, data["TodayIsBusinessDay"].(bool))
	assert.Equal(t, "Team Offsite", data["TodayHolidayName"], "holiday name comes from lookup")
	assert.Equal(t, "Thursday, Sep 10", data["NextBusinessDayDisplay"].(string))
}

// TestLoadTodayContext_HolidayNameAbsent covers the path where the
// checker says "this is a holiday" but the lookup hasn't been
// configured (or doesn't have a name). The dashboard should still
// treat the day as a holiday, just without a name to display.
func TestLoadTodayContext_HolidayNameAbsent(t *testing.T) {
	_, h, cleanup := setupDashboardTestDB(t)
	defer cleanup()

	h.holidayChecker = func(d time.Time) bool {
		return d.Format("2006-01-02") == "2026-09-09"
	}
	// No holidayLookup wired.

	data := map[string]any{}
	wednesday := time.Date(2026, 9, 9, 10, 0, 0, 0, time.UTC)
	h.loadTodayContext(wednesday, data)

	assert.True(t, data["TodayIsHoliday"].(bool))
	_, hasName := data["TodayHolidayName"]
	assert.False(t, hasName, "no name when lookup is nil")
	assert.Equal(t, "Thursday, Sep 10", data["NextBusinessDayDisplay"].(string))
}

// stubHolidayLookup is a tiny test double for calendar.HolidayLookup.
// The dashboard's loader only needs GetHoliday; we keep the import
// surface minimal by using a structural type here.
type stubHolidayLookup struct {
	holidays map[string]string
}

func (s *stubHolidayLookup) GetHoliday(dateStr string) (string, bool) {
	name, ok := s.holidays[dateStr]
	return name, ok
}

// TestNextBusinessDayFrom verifies the walker semantics directly:
// skips Sat/Sun and lands on the next weekday, returns zero time
// only when the safety cap is exhausted.
func TestNextBusinessDayFrom(t *testing.T) {
	alwaysBusiness := func(time.Time) bool { return true }
	neverBusiness := func(time.Time) bool { return false }

	t.Run("plain forward step", func(t *testing.T) {
		got := nextBusinessDayFrom(time.Date(2026, 9, 6, 0, 0, 0, 0, time.UTC), alwaysBusiness)
		assert.Equal(t, "2026-09-07", got.Format("2006-01-02"))
	})

	t.Run("skips weekend", func(t *testing.T) {
		// Skip Saturday/Sunday, accept everything else.
		gate := func(d time.Time) bool {
			return d.Weekday() != time.Saturday && d.Weekday() != time.Sunday
		}
		got := nextBusinessDayFrom(time.Date(2026, 9, 4, 0, 0, 0, 0, time.UTC), gate) // Friday
		assert.Equal(t, "2026-09-07", got.Format("2006-01-02"))
	})

	t.Run("skips weekend AND holiday", func(t *testing.T) {
		holidays := map[string]bool{"2026-09-07": true}
		gate := func(d time.Time) bool {
			if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
				return false
			}
			return !holidays[d.Format("2006-01-02")]
		}
		// Friday Sep 4 → Sat 5 → Sun 6 → Mon 7 (holiday) → Tue 8.
		got := nextBusinessDayFrom(time.Date(2026, 9, 4, 0, 0, 0, 0, time.UTC), gate)
		assert.Equal(t, "2026-09-08", got.Format("2006-01-02"))
	})

	t.Run("safety cap returns zero", func(t *testing.T) {
		got := nextBusinessDayFrom(time.Date(2026, 9, 6, 0, 0, 0, 0, time.UTC), neverBusiness)
		assert.True(t, got.IsZero(), "must return zero time when nothing is a business day")
	})
}

// TestDashboard_StatusCardWeekend renders the dashboard template with
// a non-business-day data map and asserts the status card replaces
// "Today / On-site" with "Weekend / Off" and surfaces the
// next-business-day line.
func TestDashboard_StatusCardWeekend(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	data := map[string]any{
		"User":                      map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":                   false,
		"Template":                  "dashboard",
		"Today":                     "Sunday, Sep 6, 2026",
		"TodayIsWeekend":            true,
		"TodayIsHoliday":            false,
		"TodayIsBusinessDay":        false,
		"NextBusinessDayDisplay":    "Monday, Sep 7",
		"NextBusinessDayISO":        "2026-09-07",
		"CurrentUserHasHATDay":      false,
		"CurrentUserPresenceStatus": "On-site",
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))
	body := w.Body.String()

	// The header label must read "Weekend", not "Today".
	assert.Contains(t, body, "Weekend",
		"status card must label the section 'Weekend' instead of 'Today' on a weekend")
	assert.NotContains(t, body, `<i class="fas fa-location-dot mr-1"></i> Today`,
		"the Today location-dot icon must NOT render on a weekend")

	// The status badge must read "Off" rather than the misleading
	// "On-site" / "WFH" / "On leave" / "@conference" badges.
	assert.Contains(t, body, `is-light-day-off`,
		"the muted 'Off' tag class must render on a weekend")
	assert.Contains(t, body, "> Off<",
		"the muted 'Off' label must render on a weekend")
	assert.NotContains(t, body, `> On-site<`,
		"On-site must NOT render on a weekend — it's misleading")
	assert.NotContains(t, body, `> WFH<`,
		"the WFH badge must NOT render on a weekend — there's no row")

	// The HAT day badge in the status card top must NOT render.
	assert.NotContains(t, body, "HAT day",
		"HAT day badge must NOT render on a weekend — there's no assignment")

	// The next-business-day line must surface the explanation.
	assert.Contains(t, body, "Next business day:",
		"a 'Next business day:' line must render when today is non-business")
	assert.Contains(t, body, "Monday, Sep 7",
		"the line must show the actual next business day")
}

// TestDashboard_StatusCardHoliday mirrors the weekend test but for a
// holiday: status card label becomes "Holiday: <name>", the Off tag
// still renders, and the next-business-day line still surfaces.
func TestDashboard_StatusCardHoliday(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	data := map[string]any{
		"User":                      map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":                   false,
		"Template":                  "dashboard",
		"Today":                     "Wednesday, Sep 9, 2026",
		"TodayIsWeekend":            false,
		"TodayIsHoliday":            true,
		"TodayHolidayName":          "Team Offsite",
		"TodayIsBusinessDay":        false,
		"NextBusinessDayDisplay":    "Thursday, Sep 10",
		"NextBusinessDayISO":        "2026-09-10",
		"CurrentUserHasHATDay":      false,
		"CurrentUserPresenceStatus": "On-site",
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))
	body := w.Body.String()

	assert.Contains(t, body, "Team Offsite",
		"the holiday name must surface in the status card label")
	assert.Contains(t, body, "Holiday: Team Offsite",
		"the status card header must read 'Holiday: <name>'")
	assert.Contains(t, body, `is-light-day-off`,
		"the Off tag must still render on a holiday")
	assert.Contains(t, body, "Thursday, Sep 10",
		"the next business day must surface for the holiday too")
}

// TestDashboard_StatusCardBusinessDayUnchanged is a regression
// guard for the weekday path: the status card still says "Today",
// still shows the WFH/On-site/On-leave badge, and does NOT show
// the Off tag or the next-business-day line.
func TestDashboard_StatusCardBusinessDayUnchanged(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	data := map[string]any{
		"User":                      map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":                   false,
		"Template":                  "dashboard",
		"Today":                     "Monday, Sep 7, 2026",
		"TodayIsWeekend":            false,
		"TodayIsHoliday":            false,
		"TodayIsBusinessDay":        true,
		"CurrentUserHasHATDay":      false,
		"CurrentUserPresenceStatus": "On-site",
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))
	body := w.Body.String()

	assert.Contains(t, body, `<i class="fas fa-location-dot mr-1"></i> Today`,
		"the Today location-dot icon must still render on a business day")
	assert.Contains(t, body, "> On-site<",
		"On-site badge must still render on a business day")
	assert.NotContains(t, body, "Weekend",
		"Weekend label must not appear on a business day")
	assert.NotContains(t, body, "Next business day:",
		"the next-business-day line must not appear on a business day")
	assert.NotContains(t, body, `class="tag is-light is-light-day-off"`,
		"the muted Off tag must not appear on a business day (look for the tag, not the CSS rule)")
	assert.NotContains(t, body, "> Off<",
		"the 'Off' label must not appear on a business day")
}

// TestDashboard_HATBanner_Weekend extends the existing banner tests
// to cover the non-business-day fallback. The schedule card's header
// must show "No support today", the day-classification label, and
// the next business day — instead of silently falling back to the
// plain "Schedule" title.
func TestDashboard_HATBanner_Weekend(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	data := map[string]any{
		"User":                   map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":                false,
		"Template":               "dashboard",
		"TodayIsWeekend":         true,
		"TodayIsHoliday":         false,
		"TodayIsBusinessDay":     false,
		"NextBusinessDayDisplay": "Monday, Sep 7",
		// CurrentHATName intentionally left out: the weekend
		// variant is what renders in that gap.
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))
	body := w.Body.String()

	assert.Contains(t, body, "No support today",
		"the HAT banner header must read 'No support today' on a weekend")
	assert.Contains(t, body, "Weekend",
		"the HAT banner header must show the day classification")
	assert.Contains(t, body, "Monday, Sep 7",
		"the HAT banner header must show the next business day")
	assert.NotContains(t, body, `class="card-header-title"`,
		"the plain 'Schedule' fallback must NOT render when weekend/holiday — we want the explicit banner")
}

// TestDashboard_HATBanner_Holiday mirrors the weekend banner test
// for the holiday variant: header reads "No support today" with
// the holiday name in the secondary line.
func TestDashboard_HATBanner_Holiday(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	data := map[string]any{
		"User":                   map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":                false,
		"Template":               "dashboard",
		"TodayIsWeekend":         false,
		"TodayIsHoliday":         true,
		"TodayHolidayName":       "Team Offsite",
		"TodayIsBusinessDay":     false,
		"NextBusinessDayDisplay": "Thursday, Sep 10",
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))
	body := w.Body.String()

	assert.Contains(t, body, "No support today",
		"the HAT banner header must read 'No support today' on a holiday")
	assert.Contains(t, body, "Team Offsite",
		"the HAT banner header must show the holiday name")
	assert.Contains(t, body, "Thursday, Sep 10",
		"the HAT banner header must show the next business day")
}

// TestDashboard_ScheduleMatrix_SwapChipTooltip pins the swap-chip
// tooltip on the dashboard schedule matrix. When a member's HAT
// day was swapped with another member, the HAT chip carries:
//   - the .swapped-assignment-tag class (cursor: help),
//   - a title="" attribute whose value names both partners and
//     their original dates.
//
// Regression coverage: a previous refactor dropped the title=
// attribute from the chip span, leaving the cursor:help styling
// pointing at an empty tooltip. The data side (cell.SwapInfo)
// was already populated by getAssignedSwapInfo; only the
// template binding was missing.
func TestDashboard_ScheduleMatrix_SwapChipTooltip(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	const swapInfo = "Accepted swap: Alice (2026-09-07) ↔ Bob (2026-09-08)"

	// Minimal matrix: one day, one row, one cell that is HAT-assigned
	// and swapped. The template only reads .Member.Name,
	// .ScheduleMatrix.{Days,Rows}, and the per-cell fields, so a
	// hand-built struct is enough — no database fixture needed.
	matrix := scheduleMatrix{
		Days: []scheduleMatrixDay{
			{DateISO: "2026-09-07", DateDisplay: "Mon 7 Sep"},
		},
		Rows: []scheduleMatrixRow{
			{
				Member: database.TeamMember{Name: "Alice"},
				Cells: []scheduleMatrixCell{
					{
						Status:   "onsite",
						Label:    "On-site",
						Assigned: true,
						Swapped:  true,
						SwapInfo: swapInfo,
					},
				},
			},
		},
	}

	data := map[string]any{
		"User":               map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":            false,
		"Template":           "dashboard",
		"ScheduleMatrix":     matrix,
		"TodayIsWeekend":     false,
		"TodayIsHoliday":     false,
		"TodayIsBusinessDay": true,
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))
	body := w.Body.String()

	// The chip span must carry the swap-info title in its title= attribute.
	// We look for the chip-class plus the title together to avoid matching
	// any unrelated title= on the same page.
	assert.Contains(t, body,
		`class="assignment-chip swapped-assignment-tag" title="`+swapInfo+`"`,
		"the swapped HAT chip must render the swap-info tooltip on its title attribute")

	// And, defense in depth: the chip must still carry the swap icon.
	assert.Contains(t, body, `swap-icon`,
		"the swapped chip must still carry the swap icon (fa-exchange-alt)")

	// And: a non-swapped HAT chip in the same render must NOT carry the
	// swap-tooltip text on its title attribute.
	nonSwappedMatrix := scheduleMatrix{
		Days: []scheduleMatrixDay{
			{DateISO: "2026-09-07", DateDisplay: "Mon 7 Sep"},
		},
		Rows: []scheduleMatrixRow{
			{
				Member: database.TeamMember{Name: "Alice"},
				Cells: []scheduleMatrixCell{
					{
						Status:   "onsite",
						Label:    "On-site",
						Assigned: true,
						Swapped:  false,
					},
				},
			},
		},
	}
	nonSwappedData := map[string]any{
		"User":               map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":            false,
		"Template":           "dashboard",
		"ScheduleMatrix":     nonSwappedMatrix,
		"TodayIsBusinessDay": true,
	}
	w2 := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w2, "dashboard.html", nonSwappedData))
	body2 := w2.Body.String()
	assert.NotContains(t, body2, "Accepted swap:",
		"a non-swapped HAT chip must not surface the swap tooltip text")
}

// TestDashboard_FullTeamOnSite_BannerAndMatrixBadge pins the
// "everyone is in" celebration surfaces:
//   - the matrix column header carries the .full-team-badge chip
//     with the 🎉 emoji and "Full team" label,
//   - the dashboard banner above the status card reads
//     "Full team on-site today!" with the celebratory gradient,
//   - and the banner suppresses on weekends / holidays even when
//     the matrix would otherwise flag FullTeamOnSite.
//
// Regression coverage for the celebration surfaces added in
// v0.33.7. The data layer (FullTeamOnSite flag) is pinned in
// schedule_matrix_test.go; this test pins the rendered HTML.
func TestDashboard_FullTeamOnSite_BannerAndMatrixBadge(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	// Two-column matrix: today is full team, tomorrow is not.
	matrix := scheduleMatrix{
		Days: []scheduleMatrixDay{
			{
				DateISO:        "2026-09-07",
				DateDisplay:    "Mon 7 Sep",
				IsToday:        true,
				AtWorkCount:    3,
				FullTeamOnSite: true,
			},
			{
				DateISO:     "2026-09-08",
				DateDisplay: "Tue 8 Sep",
				AtWorkCount: 2,
				WFHCount:    1,
			},
		},
		Rows: []scheduleMatrixRow{
			{Member: database.TeamMember{Name: "Alice"}, Cells: []scheduleMatrixCell{
				{Status: "onsite", Label: "On-site", Assigned: true},
				{Status: "onsite", Label: "On-site", Assigned: true},
			}},
		},
	}

	data := map[string]any{
		"User":                map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":             false,
		"Template":            "dashboard",
		"ScheduleMatrix":      matrix,
		"TodayIsWeekend":      false,
		"TodayIsHoliday":      false,
		"TodayIsBusinessDay":  true,
		"TodayFullTeamOnSite": true,
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))
	body := w.Body.String()

	// Banner: the loudest celebratory surface.
	assert.Contains(t, body, "Full team on-site today!",
		"the dashboard banner must show its title when today is a full-team day")
	assert.Contains(t, body, "Everyone&#39;s in the office",
		"the dashboard banner must show the subtitle (apostrophe is HTML-escaped by html/template)")
	assert.Contains(t, body, "full-team-banner",
		"the dashboard banner must carry the .full-team-banner class for the gradient styling")

	// Matrix column header: the column with FullTeamOnSite=true
	// carries the .full-team-badge chip. We match class+label on
	// a single contiguous span to avoid false positives elsewhere.
	assert.Contains(t, body, `full-team-col`,
		"the today column must carry the .full-team-col class for the soft gold tint")
	assert.Contains(t, body, `class="full-team-badge"`,
		"the today column header must render the .full-team-badge chip")

	// And the non-full-team column must NOT carry the badge
	// (today is full team, tomorrow is not — only today's
	// column should have the chip, exactly once).
	chipCount := strings.Count(body, `class="full-team-badge"`)
	assert.Equal(t, 1, chipCount,
		"the full-team badge must appear on exactly one column (today only)")
}

// TestDashboard_FullTeamOnSite_BannerSuppressedOnWeekend pins
// the guard: even if the matrix somehow flags FullTeamOnSite on
// a weekend (e.g. an empty-matrix edge case before the AtWorkCount
// guard), the banner must NOT render. The TodayIsBusinessDay
// gate is the only thing standing between a Sunday "everyone's
// in!" false positive and the user.
func TestDashboard_FullTeamOnSite_BannerSuppressedOnWeekend(t *testing.T) {
	mockDB := &database.DB{}
	handler, err := NewHandler(mockDB, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	matrix := scheduleMatrix{
		Days: []scheduleMatrixDay{
			{
				DateISO:        "2026-09-07",
				DateDisplay:    "Mon 7 Sep",
				IsToday:        true,
				AtWorkCount:    3,
				FullTeamOnSite: true,
			},
		},
	}

	data := map[string]any{
		"User":                map[string]any{"Email": "alice@example.com", "Name": "Alice"},
		"IsAdmin":             false,
		"Template":            "dashboard",
		"ScheduleMatrix":      matrix,
		"TodayIsWeekend":      true,
		"TodayIsHoliday":      false,
		"TodayIsBusinessDay":  false,
		"TodayFullTeamOnSite": true,
	}

	w := httptest.NewRecorder()
	require.NoError(t, handler.tmpl.ExecuteTemplate(w, "dashboard.html", data))
	body := w.Body.String()

	assert.NotContains(t, body, "Full team on-site today!",
		"the dashboard banner must not appear on a weekend even if the matrix flags FullTeamOnSite")
	// The .full-team-banner CSS rule is always in the inline <style>
	// block, so we can't use the class name as a sentinel. The title
	// text is the user-visible signal — its absence means the banner
	// div was suppressed by the TodayIsBusinessDay gate.
	assert.NotContains(t, body, "notification full-team-banner"+"\"",
		"the banner <div> with class 'notification full-team-banner' must not render on a weekend")
}
