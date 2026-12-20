package wfh

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSettlePendingRequests_TheHousekeepingRunsWithoutPendingRequests
// pins that the settlement's housekeeping runs even when there is
// nothing to settle.
//
// The early return for "no pending requests" sat above the swap
// auto-cancel and the co-presence backfill, so in the steady state —
// a team that only uses recurring WFH, or everything settled by the
// previous tick — every tick took that early return: an expired
// pending swap was never cancelled and the member could never swap
// that day again, and the co-presence table grew without bound.
func TestSettlePendingRequests_TheHousekeepingRunsWithoutPendingRequests(t *testing.T) {
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	// Two members with no row for the day: they are the on-site
	// cohort the co-presence backfill writes a pair for.
	seedPickerMember(t, ctx, db, "Carol", "carol@example.com")
	seedPickerMember(t, ctx, db, "Dave", "dave@example.com")

	// The most recent weekday before today: the backfill writes the
	// last seven working days, and the swap is stale from yesterday.
	past := time.Now().UTC().AddDate(0, 0, -1)
	for past.Weekday() == time.Saturday || past.Weekday() == time.Sunday {
		past = past.AddDate(0, 0, -1)
	}
	pastDate := past.Format("2006-01-02")

	// An assigned row from that day with a pending swap: the swap is
	// stale and must be cancelled.
	_, err = db.ExecContext(ctx,
		`INSERT INTO wfh_requests (id, member_id, date, status, origin)
		 VALUES (?, ?, ?, 'approved', 'assigned')`,
		"assigned-past", aliceID, pastDate)
	require.NoError(t, err)
	swapID, err := db.CreateWFHAssignmentSwap(ctx, "assigned-past", bobID, pastDate)
	require.NoError(t, err)

	cfg := testConfig()
	cfg.CoPresenceEnabled = true
	cfg.CoPresenceRetentionDays = 30
	svc := NewService(db, cfg)

	// Nothing is pending: the tick takes the early return.
	pending, err := db.GetPendingForSettlement(ctx, time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02"))
	require.NoError(t, err)
	require.Empty(t, pending)

	require.NoError(t, svc.SettlePendingRequests(ctx))

	swap, err := db.GetWFHAssignmentSwapByID(ctx, swapID)
	require.NoError(t, err)
	assert.Equal(t, "cancelled", swap.Status,
		"an expired pending swap must be cancelled even when there is nothing to settle")

	assert.Positive(t, countCoPresence(t, ctx, db, pastDate),
		"the co-presence backfill must run even when there is nothing to settle")
}
