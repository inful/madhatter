package database

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedAcceptedSwapUser inserts a users row so the withdrawn_by
// foreign key has something to point at. The accepting user is the
// one who presses the accept button.
func seedAcceptedSwapUser(t *testing.T, db *DB, id string) {
	t.Helper()
	ctx := context.Background()
	_, err := db.ExecContext(ctx,
		`INSERT INTO users (id, email, name, provider, provider_id, is_admin, is_active)
		 VALUES (?, ?, ?, 'test', ?, 0, 1)`,
		id, id+"@example.com", id, id)
	require.NoError(t, err)
}

// wfhDate converts a "2006-01-02" string to the time.Time the
// database layer binds for a wfh_requests date column. The driver
// writes it as an RFC-8601 timestamp, so two rows for the same day
// carry the same text and the UNIQUE(member_id, date) constraint
// sees them as the same day.
func wfhDate(date string) time.Time {
	t, err := time.Parse("2006-01-02", date)
	if err != nil {
		panic(err)
	}
	return t
}

// TestAcceptWFHAssignmentSwap_MovesTheDayToTheTarget pins the
// contract the model documents: accepting a WFH assignment swap
// withdraws the requester's assigned row and inserts an approved
// origin='swap' row for the target, so the day the target agreed to
// take is actually theirs.
//
// Before the fix the accept path only flipped the swap's status —
// the requester kept the assigned day, the target got nothing, and
// both were told the swap was accepted.
func TestAcceptWFHAssignmentSwap_MovesTheDayToTheTarget(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	seedAcceptedSwapUser(t, db, "acceptor-1")

	date := time.Now().UTC().AddDate(0, 0, 5).Format("2006-01-02")
	assignedID := "assigned-accept-db"
	_, err = db.ExecContext(ctx,
		`INSERT INTO wfh_requests (id, member_id, date, status, origin)
		 VALUES (?, ?, ?, 'approved', 'assigned')`,
		assignedID, aliceID, wfhDate(date))
	require.NoError(t, err)

	swapID, err := db.CreateWFHAssignmentSwap(ctx, assignedID, bobID, date)
	require.NoError(t, err)

	require.NoError(t, db.AcceptWFHAssignmentSwap(ctx, swapID, "acceptor-1"))

	// The requester's assigned row is withdrawn, and it names the
	// actor so the row cannot be resurrected by the owner.
	requesterRow, err := db.GetWFHRequestByID(ctx, assignedID)
	require.NoError(t, err)
	assert.Equal(t, WFHStatusWithdrawn, requesterRow.Status)
	require.NotNil(t, requesterRow.WithdrawnBy)
	assert.Equal(t, "acceptor-1", *requesterRow.WithdrawnBy)

	// The target holds an approved row for the same date.
	targetRow, err := db.GetWFHRequestByMemberAndDate(ctx, bobID, date)
	require.NoError(t, err)
	assert.Equal(t, WFHStatusApproved, targetRow.Status)
	assert.Equal(t, "swap", targetRow.Origin)
	assert.Equal(t, date, targetRow.Date)

	// The swap itself is accepted.
	swap, err := db.GetWFHAssignmentSwapByID(ctx, swapID)
	require.NoError(t, err)
	assert.Equal(t, string(WFHSwapStatusAccepted), swap.Status)
}

// TestAcceptWFHAssignmentSwap_NotPending pins the state guard: a
// swap that was already resolved cannot be accepted again (the
// second accept would withdraw the requester's row a second time
// and insert a second row for the target).
func TestAcceptWFHAssignmentSwap_NotPending(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	seedAcceptedSwapUser(t, db, "acceptor-2")

	date := time.Now().UTC().AddDate(0, 0, 5).Format("2006-01-02")
	assignedID := "assigned-accept-db-2"
	_, err = db.ExecContext(ctx,
		`INSERT INTO wfh_requests (id, member_id, date, status, origin)
		 VALUES (?, ?, ?, 'approved', 'assigned')`,
		assignedID, aliceID, wfhDate(date))
	require.NoError(t, err)

	swapID, err := db.CreateWFHAssignmentSwap(ctx, assignedID, bobID, date)
	require.NoError(t, err)

	require.NoError(t, db.UpdateWFHAssignmentSwapStatus(ctx, swapID, WFHSwapStatusRejected, time.Now().UTC()))

	err = db.AcceptWFHAssignmentSwap(ctx, swapID, "acceptor-2")
	require.Error(t, err)

	// Nothing moved: the requester still holds the day.
	requesterRow, err := db.GetWFHRequestByID(ctx, assignedID)
	require.NoError(t, err)
	assert.Equal(t, WFHStatusApproved, requesterRow.Status)

	targetRow, err := db.GetWFHRequestByMemberAndDate(ctx, bobID, date)
	require.ErrorIs(t, err, ErrWFHNotFound)
	assert.Nil(t, targetRow)
}

// TestAcceptWFHAssignmentSwap_TargetAlreadyWFH pins the rollback:
// the target already has a WFH row for that date, so the insert
// fails the UNIQUE(member_id, date) constraint and the whole
// transaction is abandoned — the requester keeps their day.
func TestAcceptWFHAssignmentSwap_TargetAlreadyWFH(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	seedAcceptedSwapUser(t, db, "acceptor-3")

	date := time.Now().UTC().AddDate(0, 0, 5).Format("2006-01-02")
	assignedID := "assigned-accept-db-3"
	_, err = db.ExecContext(ctx,
		`INSERT INTO wfh_requests (id, member_id, date, status, origin)
		 VALUES (?, ?, ?, 'approved', 'assigned')`,
		assignedID, aliceID, wfhDate(date))
	require.NoError(t, err)

	_, err = db.ExecContext(ctx,
		`INSERT INTO wfh_requests (id, member_id, date, status, origin)
		 VALUES (?, ?, ?, 'approved', 'ad_hoc')`,
		"bob-own-row", bobID, wfhDate(date))
	require.NoError(t, err)

	swapID, err := db.CreateWFHAssignmentSwap(ctx, assignedID, bobID, date)
	require.NoError(t, err)

	require.Error(t, db.AcceptWFHAssignmentSwap(ctx, swapID, "acceptor-3"))

	// The requester keeps the day and the swap is still pending.
	requesterRow, err := db.GetWFHRequestByID(ctx, assignedID)
	require.NoError(t, err)
	assert.Equal(t, WFHStatusApproved, requesterRow.Status)

	swap, err := db.GetWFHAssignmentSwapByID(ctx, swapID)
	require.NoError(t, err)
	assert.Equal(t, string(WFHSwapStatusPending), swap.Status)
}
