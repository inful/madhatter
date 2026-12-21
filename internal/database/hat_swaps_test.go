package database

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateHatSwap_RejectsConflictingPendingAssignmentAcrossColumns(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	charlieID, err := db.AddTeamMember(ctx, "Charlie", "charlie@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)
	charlieAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 2).Format("2006-01-02"), charlieID, false, nil)
	require.NoError(t, err)

	_, err = db.CreateHatSwap(ctx, aliceAssignmentID, bobAssignmentID, aliceID, bobID)
	require.NoError(t, err)

	_, err = db.CreateHatSwap(ctx, charlieAssignmentID, aliceAssignmentID, charlieID, aliceID)
	require.Error(t, err)
}

func TestExecuteSwap_RejectsPastAssignments(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, -3)
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)

	swapID, err := db.CreateHatSwap(ctx, aliceAssignmentID, bobAssignmentID, aliceID, bobID)
	require.NoError(t, err)

	err = db.ExecuteSwap(ctx, swapID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "passed")

	aliceAssignment, err := db.GetAssignmentByID(ctx, aliceAssignmentID)
	require.NoError(t, err)
	assert.Equal(t, aliceID, aliceAssignment.MemberID)

	bobAssignment, err := db.GetAssignmentByID(ctx, bobAssignmentID)
	require.NoError(t, err)
	assert.Equal(t, bobID, bobAssignment.MemberID)
}

func TestExecuteSwap_SwapsMembersAndSetsIsSwapped(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)

	swapID, err := db.CreateHatSwap(ctx, aliceAssignmentID, bobAssignmentID, aliceID, bobID)
	require.NoError(t, err)

	err = db.ExecuteSwap(ctx, swapID)
	require.NoError(t, err)

	aliceAssignment, err := db.GetAssignmentByID(ctx, aliceAssignmentID)
	require.NoError(t, err)
	assert.Equal(t, bobID, aliceAssignment.MemberID)
	assert.True(t, aliceAssignment.IsSwapped)

	bobAssignment, err := db.GetAssignmentByID(ctx, bobAssignmentID)
	require.NoError(t, err)
	assert.Equal(t, aliceID, bobAssignment.MemberID)
	assert.True(t, bobAssignment.IsSwapped)

	swap, err := db.GetHatSwapByID(ctx, swapID)
	require.NoError(t, err)
	assert.Equal(t, SwapStatusAccepted, swap.Status)
}

func TestCleanupExpiredPendingSwaps_CancelsExpiredPending(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	pastDate := time.Now().AddDate(0, 0, -3)
	futureDate := time.Now().AddDate(0, 0, 7)

	alicePastID, err := db.CreateRotaAssignment(ctx, pastDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobFutureID, err := db.CreateRotaAssignment(ctx, futureDate.Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)

	swapID, err := db.CreateHatSwap(ctx, alicePastID, bobFutureID, aliceID, bobID)
	require.NoError(t, err)

	affected, err := db.CleanupExpiredPendingSwaps(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), affected)

	swap, err := db.GetHatSwapByID(ctx, swapID)
	require.NoError(t, err)
	assert.Equal(t, SwapStatusCancelled, swap.Status)
}

func TestExecuteSwap_DoesNotMarkUnrelatedAssignments(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	charlieID, err := db.AddTeamMember(ctx, "Charlie", "charlie@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)
	charlieAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 2).Format("2006-01-02"), charlieID, false, nil)
	require.NoError(t, err)

	swapID, err := db.CreateHatSwap(ctx, aliceAssignmentID, bobAssignmentID, aliceID, bobID)
	require.NoError(t, err)

	err = db.ExecuteSwap(ctx, swapID)
	require.NoError(t, err)

	charlieAssignment, err := db.GetAssignmentByID(ctx, charlieAssignmentID)
	require.NoError(t, err)
	assert.False(t, charlieAssignment.IsSwapped)
	assert.Equal(t, charlieID, charlieAssignment.MemberID)
}

// ---------------------------------------------------------------------------
// ValidateSwapAssignments
// ---------------------------------------------------------------------------

func TestValidateSwapAssignments_SameAssignment_ReturnsErrSwapSameAssignment(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	date := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
	assignmentID, err := db.CreateRotaAssignment(ctx, date, aliceID, false, nil)
	require.NoError(t, err)

	_, _, err = db.ValidateSwapAssignments(ctx, assignmentID, assignmentID, aliceID)
	require.ErrorIs(t, err, ErrSwapSameAssignment)
}

func TestValidateSwapAssignments_RequesterNotFound_ReturnsErrRequesterAssignmentNotFound(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	date := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, date, bobID, false, nil)
	require.NoError(t, err)

	_, _, err = db.ValidateSwapAssignments(ctx, "nonexistent-id", bobAssignmentID, aliceID)
	require.ErrorIs(t, err, ErrRequesterAssignmentNotFound)
}

func TestValidateSwapAssignments_TargetNotFound_ReturnsErrTargetAssignmentNotFound(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	date := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, date, aliceID, false, nil)
	require.NoError(t, err)

	_, _, err = db.ValidateSwapAssignments(ctx, aliceAssignmentID, "nonexistent-id", aliceID)
	require.ErrorIs(t, err, ErrTargetAssignmentNotFound)
}

func TestValidateSwapAssignments_NotOwner_ReturnsErrSwapNotOwner(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	charlieID, err := db.AddTeamMember(ctx, "Charlie", "charlie@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)

	// Charlie tries to swap Alice's assignment
	_, _, err = db.ValidateSwapAssignments(ctx, aliceAssignmentID, bobAssignmentID, charlieID)
	require.ErrorIs(t, err, ErrSwapNotOwner)
}

func TestValidateSwapAssignments_SelfTarget_ReturnsErrSwapTargetSelf(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	a1, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	a2, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)

	_, _, err = db.ValidateSwapAssignments(ctx, a1, a2, aliceID)
	require.ErrorIs(t, err, ErrSwapTargetSelf)
}

func TestValidateSwapAssignments_RequesterDatePassed_ReturnsErrSwapRequesterDatePassed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, cleanup := setupTestDB(t)
		t.Cleanup(cleanup)

		ctx := context.Background()
		aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
		require.NoError(t, err)
		bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
		require.NoError(t, err)

		pastDate := time.Now().UTC().AddDate(0, 0, -3).Format("2006-01-02")
		futureDate := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
		aliceAssignmentID, err := db.CreateRotaAssignment(ctx, pastDate, aliceID, false, nil)
		require.NoError(t, err)
		bobAssignmentID, err := db.CreateRotaAssignment(ctx, futureDate, bobID, false, nil)
		require.NoError(t, err)

		_, _, err = db.ValidateSwapAssignments(ctx, aliceAssignmentID, bobAssignmentID, aliceID)
		require.ErrorIs(t, err, ErrSwapRequesterDatePassed)
	})
}

func TestValidateSwapAssignments_TargetDatePassed_ReturnsErrSwapTargetDatePassed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, cleanup := setupTestDB(t)
		t.Cleanup(cleanup)

		ctx := context.Background()
		aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
		require.NoError(t, err)
		bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
		require.NoError(t, err)

		futureDate := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
		pastDate := time.Now().UTC().AddDate(0, 0, -3).Format("2006-01-02")
		aliceAssignmentID, err := db.CreateRotaAssignment(ctx, futureDate, aliceID, false, nil)
		require.NoError(t, err)
		bobAssignmentID, err := db.CreateRotaAssignment(ctx, pastDate, bobID, false, nil)
		require.NoError(t, err)

		_, _, err = db.ValidateSwapAssignments(ctx, aliceAssignmentID, bobAssignmentID, aliceID)
		require.ErrorIs(t, err, ErrSwapTargetDatePassed)
	})
}

func TestValidateSwapAssignments_Valid_ReturnsAssignments(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)

	reqA, tgtA, err := db.ValidateSwapAssignments(ctx, aliceAssignmentID, bobAssignmentID, aliceID)
	require.NoError(t, err)
	assert.Equal(t, aliceAssignmentID, reqA.ID)
	assert.Equal(t, bobAssignmentID, tgtA.ID)
}

// ---------------------------------------------------------------------------
// validateSwapAssignmentDates
// ---------------------------------------------------------------------------

func TestValidateSwapAssignmentDates_InvalidRequesterDate_ReturnsErrSwapRequesterDateInvalid(t *testing.T) {
	err := validateSwapAssignmentDates("not-a-date", time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02"))
	require.ErrorIs(t, err, ErrSwapRequesterDateInvalid)
}

func TestValidateSwapAssignmentDates_InvalidTargetDate_ReturnsErrSwapTargetDateInvalid(t *testing.T) {
	err := validateSwapAssignmentDates(time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02"), "not-a-date")
	require.ErrorIs(t, err, ErrSwapTargetDateInvalid)
}

func TestValidateSwapAssignmentDates_RequesterDateInPast_ReturnsErrSwapRequesterDatePassed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Use -3 days rather than -1 to keep the test robust against the
		// boundary where local time and UTC differ by a day. synctest
		// freezes time inside the bubble, so the comparison is also
		// deterministic.
		past := time.Now().UTC().AddDate(0, 0, -3).Format("2006-01-02")
		future := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
		err := validateSwapAssignmentDates(past, future)
		require.ErrorIs(t, err, ErrSwapRequesterDatePassed)
	})
}

func TestValidateSwapAssignmentDates_TargetDateInPast_ReturnsErrSwapTargetDatePassed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		future := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
		past := time.Now().UTC().AddDate(0, 0, -3).Format("2006-01-02")
		err := validateSwapAssignmentDates(future, past)
		require.ErrorIs(t, err, ErrSwapTargetDatePassed)
	})
}

func TestValidateSwapAssignmentDates_BothFuture_ReturnsNil(t *testing.T) {
	future1 := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
	future2 := time.Now().UTC().AddDate(0, 0, 14).Format("2006-01-02")
	err := validateSwapAssignmentDates(future1, future2)
	require.NoError(t, err)
}

// ---------------------------------------------------------------------------
// CheckNoOpenSwaps
// ---------------------------------------------------------------------------

func TestCheckNoOpenSwaps_NoOpenSwap_ReturnsNil(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	date := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
	assignmentID, err := db.CreateRotaAssignment(ctx, date, aliceID, false, nil)
	require.NoError(t, err)

	err = db.CheckNoOpenSwaps(ctx, assignmentID)
	require.NoError(t, err)
}

func TestCheckNoOpenSwaps_OpenSwapExists_ReturnsErrSwapAssignmentBusy(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)

	_, err = db.CreateHatSwap(ctx, aliceAssignmentID, bobAssignmentID, aliceID, bobID)
	require.NoError(t, err)

	err = db.CheckNoOpenSwaps(ctx, aliceAssignmentID)
	require.ErrorIs(t, err, ErrSwapAssignmentBusy)
}

func TestCheckNoOpenSwaps_SecondAssignmentBusy_ReturnsErrSwapAssignmentBusy(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	charlieID, err := db.AddTeamMember(ctx, "Charlie", "charlie@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)
	charlieAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 2).Format("2006-01-02"), charlieID, false, nil)
	require.NoError(t, err)

	// Bob's assignment has an open swap with Charlie.
	_, err = db.CreateHatSwap(ctx, bobAssignmentID, charlieAssignmentID, bobID, charlieID)
	require.NoError(t, err)

	// Alice tries a swap involving her (free) assignment and Bob's (busy) assignment.
	err = db.CheckNoOpenSwaps(ctx, aliceAssignmentID, bobAssignmentID)
	require.ErrorIs(t, err, ErrSwapAssignmentBusy)
}

// TestExecuteSwap_RejectsSelfSwapAtExecutionTime pins the defense
// against the production anomaly: a self-swap row (requester and
// target owned by the same member) was created via some non-API
// path and reached ExecuteSwap with status='pending'. The API-level
// CreateHatSwap would have rejected the row at INSERT time, but a
// future bug (or a migration that bypassed the check) could put a
// self-swap row on disk. Without this guard, ExecuteSwap would
// happily "swap" each row to the same member_id (a wasted
// transaction) and set is_swapped=1 — leaving the dashboard showing
// a false swap badge. The guard returns ErrSwapTargetSelf so the
// caller can surface the anomaly rather than silently committing
// a no-op swap.
//
// The DB-level CHECK constraint added in migration 000028 prevents
// any FUTURE self-swap INSERT. This test guards against the
// existing-data case (pre-migration or non-API-INSERTed rows) by
// re-checking at execute time, before any side-effect can land in
// the transaction.
func TestExecuteSwap_RejectsSelfSwapAtExecutionTime(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)

	// Insert a self-swap row directly via SQL, bypassing CreateHatSwap
	// (the API path that has the check) AND the migration 000028
	// trigger (the storage-layer guard). We temporarily drop the
	// triggers, insert the bypass row, then recreate them. This
	// simulates a real production scenario where the self-swap row
	// somehow got into the DB — the only thing we can verify is
	// that executeSwapTx's in-transaction re-check catches it.
	_, err = db.ExecContext(ctx, `DROP TRIGGER IF EXISTS trg_hat_swaps_no_self_swap_insert`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `DROP TRIGGER IF EXISTS trg_hat_swaps_no_self_swap_update`)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `
			CREATE TRIGGER IF NOT EXISTS trg_hat_swaps_no_self_swap_insert
			BEFORE INSERT ON hat_swaps
			WHEN NEW.requester_member_id = NEW.target_member_id
			BEGIN
			    SELECT RAISE(ABORT, 'hat_swaps: requester_member_id and target_member_id must differ');
			END
		`)
		_, _ = db.ExecContext(context.Background(), `
			CREATE TRIGGER IF NOT EXISTS trg_hat_swaps_no_self_swap_update
			BEFORE UPDATE OF requester_member_id, target_member_id ON hat_swaps
			WHEN NEW.requester_member_id = NEW.target_member_id
			BEGIN
			    SELECT RAISE(ABORT, 'hat_swaps: requester_member_id and target_member_id must differ');
			END
		`)
	})

	swapID := "self-swap-bypass"
	_, err = db.ExecContext(ctx, `
		INSERT INTO hat_swaps (id, requester_assignment_id, target_assignment_id,
		                     requester_member_id, target_member_id, status)
		VALUES (?, ?, ?, ?, ?, 'pending')
	`, swapID, aliceAssignmentID, bobAssignmentID, aliceID, aliceID)
	require.NoError(t, err)

	// ExecuteSwap must refuse rather than commit a no-op swap that
	// leaves is_swapped=1 set on both rows.
	err = db.ExecuteSwap(ctx, swapID)
	require.ErrorIs(t, err, ErrSwapTargetSelf)

	// Confirm the rows were NOT touched: no is_swapped=1 set, member_ids
	// unchanged.
	row1, err := db.GetAssignmentByID(ctx, aliceAssignmentID)
	require.NoError(t, err)
	assert.False(t, row1.IsSwapped, "row1 must not be marked swapped on a rejected self-swap")
	row2, err := db.GetAssignmentByID(ctx, bobAssignmentID)
	require.NoError(t, err)
	assert.False(t, row2.IsSwapped, "row2 must not be marked swapped on a rejected self-swap")
}

// TestCreateHatSwap_SelfSwapRejectedAtAPI pins the API-level
// invariant: CreateHatSwap must return ErrSwapTargetSelf when the
// requester and target member_ids are equal. Pairs with the DB-level
// CHECK constraint added in migration 000028 — the API check is
// defense in depth at the storage layer's API boundary.
func TestCreateHatSwap_SelfSwapRejectedAtAPI(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	a1, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	a2, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)

	_, err = db.CreateHatSwap(ctx, a1, a2, aliceID, aliceID)
	require.ErrorIs(t, err, ErrSwapTargetSelf)
}

// TestExecuteSwap_UsesCapturedPairNotLiveOwners pins the fix for
// issue #57. Before the fix, executeSwapTx read the live member_id
// from each assignment and used THOSE for the flip. That meant if
// either assignment's owner changed between swap creation and
// acceptance (e.g. a cover-scheduler overwrite on a leave-related
// row that happened to be one side of the swap), the user saw a
// swap they did NOT make. The production backup showed a Jone ↔
// Alexey swap landing as Aashish ↔ Alexey because of exactly this
// mid-flight mutation.
//
// The fix is to use the swap row's CAPTURED requester_member_id and
// target_member_id for the flip. The swap row is the user-facing
// contract: the dashboard's "Jone ↔ Alexey" arrow shows the
// captured pair, and the flip must land that way regardless of any
// mid-flight mutations to the assignments themselves.
//
// This test exercises the production scenario directly:
//
//  1. Alice and Bob create a swap with the API path
//     (captured pair = Alice ↔ Bob, matches live owners).
//  2. Mid-flight: someone (here, the test) reassigns Alice's day
//     to Carol via direct SQL — simulating the cover scheduler
//     overwriting a leave-related row that happened to be one
//     side of the swap.
//  3. Bob accepts the swap. Pre-fix: live flip would set
//     aliceAssignment.member_id = Carol (live) and
//     bobAssignment.member_id = Alice (live) — i.e. Bob's day
//     would land at Alice but Alice's day would NOT be the swap
//     target. Post-fix: the captured pair wins, so
//     aliceAssignment.member_id = Bob and bobAssignment.member_id
//     = Alice — the swap the user actually agreed to.
func TestExecuteSwap_UsesCapturedPairNotLiveOwners(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	carolID, err := db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)

	// Captured pair at creation: Alice ↔ Bob. Live owners match.
	swapID, err := db.CreateHatSwap(ctx, aliceAssignmentID, bobAssignmentID, aliceID, bobID)
	require.NoError(t, err)

	// Mid-flight: cover-scheduler-style overwrite reassigns Alice's
	// day to Carol. Captured pair is still Alice ↔ Bob.
	_, err = db.ExecContext(ctx,
		`UPDATE rota_assignments SET member_id = ? WHERE id = ?`,
		carolID, aliceAssignmentID)
	require.NoError(t, err)

	// Sanity: live owner is now Carol, but the swap row still
	// records Alice as the requester member.
	got, err := db.GetAssignmentByID(ctx, aliceAssignmentID)
	require.NoError(t, err)
	require.Equal(t, carolID, got.MemberID, "precondition: live owner is Carol after mid-flight mutation")

	// Execute the swap. Pre-fix this would land the wrong way
	// (aliceAssignment → Bob via swap.TargetMemberID but with
	// old logic Bob goes where Alice's day is now Carol-owned).
	// Post-fix the captured pair wins.
	require.NoError(t, db.ExecuteSwap(ctx, swapID))

	// Captured pair wins: aliceAssignment ends up with Bob, NOT
	// Carol.
	got, err = db.GetAssignmentByID(ctx, aliceAssignmentID)
	require.NoError(t, err)
	assert.Equal(t, bobID, got.MemberID,
		"captured pair must win over live owner (aliceAssignment should now be Bob, not Carol)")
	assert.True(t, got.IsSwapped, "aliceAssignment must be marked swapped after ExecuteSwap")

	// bobAssignment ends up with Alice, the captured swap partner.
	got, err = db.GetAssignmentByID(ctx, bobAssignmentID)
	require.NoError(t, err)
	assert.Equal(t, aliceID, got.MemberID,
		"captured pair must win over live owner (bobAssignment should now be Alice)")
	assert.True(t, got.IsSwapped, "bobAssignment must be marked swapped after ExecuteSwap")

	// Swap record accepted.
	swap, err := db.GetHatSwapByID(ctx, swapID)
	require.NoError(t, err)
	assert.Equal(t, SwapStatusAccepted, swap.Status)
}

// TestExecuteSwap_LivePairSelfSwapAtExecuteTime pins the
// defense-in-depth live-pair self-swap check. The captured pair is
// Alice ↔ Bob (valid), but mid-flight someone reassigned both
// assignments to Alice. With the captured-pair flip semantics,
// this would silently write aliceID to both rows — a no-op swap
// with is_swapped=1 set, leaving the dashboard showing a false
// swap badge. The live-pair check in loadSwapAssignmentsForExecution
// catches this and rejects with ErrSwapTargetSelf so the caller
// can surface the anomaly.
//
// (The captured-pair self-swap case is guarded by migration 000028
// and TestExecuteSwap_RejectsSelfSwapAtExecutionTime; this test
// guards the live-pair case specifically.)
func TestExecuteSwap_LivePairSelfSwapAtExecuteTime(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)

	// Captured pair: Alice ↔ Bob.
	swapID, err := db.CreateHatSwap(ctx, aliceAssignmentID, bobAssignmentID, aliceID, bobID)
	require.NoError(t, err)

	// Mid-flight: someone reassigned Bob's day to Alice too. Live
	// pair is now Alice/Alice — a self-swap.
	_, err = db.ExecContext(ctx,
		`UPDATE rota_assignments SET member_id = ? WHERE id = ?`,
		aliceID, bobAssignmentID)
	require.NoError(t, err)

	// ExecuteSwap must refuse rather than commit a no-op swap.
	err = db.ExecuteSwap(ctx, swapID)
	require.ErrorIs(t, err, ErrSwapTargetSelf,
		"ExecuteSwap must reject when live pair is a self-swap, even if captured pair is fine")

	// Confirm neither row was touched: no is_swapped=1, member_ids
	// unchanged from the mid-flight state.
	gotA, err := db.GetAssignmentByID(ctx, aliceAssignmentID)
	require.NoError(t, err)
	assert.False(t, gotA.IsSwapped, "aliceAssignment must not be marked swapped on a rejected self-swap")
	assert.Equal(t, aliceID, gotA.MemberID)

	gotB, err := db.GetAssignmentByID(ctx, bobAssignmentID)
	require.NoError(t, err)
	assert.False(t, gotB.IsSwapped, "bobAssignment must not be marked swapped on a rejected self-swap")
	assert.Equal(t, aliceID, gotB.MemberID)
}

// TestReconcileAcceptedSwap_DryRun pins the dry-run semantics:
// ReconcileAcceptedSwap with apply=false reports drift without
// touching the rows. The captures-pair / live-pair semantic change
// in v0.32.5 only affects FUTURE swaps; this command is the
// historical-repair path for production swaps whose member_ids
// drifted (e.g. a cover-scheduler stomp before v0.32.3).
func TestReconcileAcceptedSwap_DryRun(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)

	swapID, err := db.CreateHatSwap(ctx, aliceAssignmentID, bobAssignmentID, aliceID, bobID)
	require.NoError(t, err)
	require.NoError(t, db.ExecuteSwap(ctx, swapID))

	// Simulate production drift: a cover-scheduler stomp reverted
	// Bob's row to Bob. The swap record still says Alice ↔ Bob.
	_, err = db.ExecContext(ctx,
		`UPDATE rota_assignments SET member_id = ?, is_swapped = 0 WHERE id = ?`,
		bobID, bobAssignmentID)
	require.NoError(t, err)

	res, err := db.ReconcileAcceptedSwap(ctx, swapID, false)
	require.NoError(t, err)

	// Both sides drift: target's member_id is back to Bob (should be
	// Alice per the captured pair), and both rows have is_swapped=0
	// cleared (only the target row here, since the requester is
	// untouched by the simulated stomp). The drift list surfaces
	// exactly what the apply pass will fix.
	require.NotEmpty(t, res.TargetDrift, "stomp on target row must surface as drift in dry-run")

	// Verify the rows are STILL drifted — dry-run must not mutate.
	got, err := db.GetAssignmentByID(ctx, bobAssignmentID)
	require.NoError(t, err)
	assert.Equal(t, bobID, got.MemberID, "dry-run must not flip member_id back to captured pair")
	assert.False(t, got.IsSwapped, "dry-run must not set is_swapped")
}

// TestReconcileAcceptedSwap_AppliesCapturedPair pins the apply
// path: after ReconcileAcceptedSwap(apply=true), both rows match
// the captured swap pair and both have is_swapped=1. Reproduces
// the production recovery flow: a swap exists in the database,
// the assignment rows drifted, the operator runs the CLI command
// to repair.
func TestReconcileAcceptedSwap_AppliesCapturedPair(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)

	swapID, err := db.CreateHatSwap(ctx, aliceAssignmentID, bobAssignmentID, aliceID, bobID)
	require.NoError(t, err)
	require.NoError(t, db.ExecuteSwap(ctx, swapID))

	// Drift simulation: stomp Bob's row back to Bob (the captured
	// pair wants Alice there) and clear is_swapped on both rows.
	_, err = db.ExecContext(ctx,
		`UPDATE rota_assignments SET member_id = ?, is_swapped = 0 WHERE id = ?`,
		bobID, bobAssignmentID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		`UPDATE rota_assignments SET is_swapped = 0 WHERE id = ?`,
		aliceAssignmentID)
	require.NoError(t, err)

	res, err := db.ReconcileAcceptedSwap(ctx, swapID, true)
	require.NoError(t, err)
	assert.NotEmpty(t, res.TargetDrift, "stomp must produce drift report")

	// After apply: both rows match the captured pair, both have
	// is_swapped=1.
	gotA, err := db.GetAssignmentByID(ctx, aliceAssignmentID)
	require.NoError(t, err)
	assert.Equal(t, bobID, gotA.MemberID, "Alice's row should now be Bob (target_member_id)")
	assert.True(t, gotA.IsSwapped)

	gotB, err := db.GetAssignmentByID(ctx, bobAssignmentID)
	require.NoError(t, err)
	assert.Equal(t, aliceID, gotB.MemberID, "Bob's row should now be Alice (requester_member_id)")
	assert.True(t, gotB.IsSwapped)
}

// TestReconcileAcceptedSwap_Idempotent pins the idempotency
// invariant: re-running on an already-reconciled swap produces an
// empty drift list (every column already matches). Without this,
// the CLI's `--all` flag would be unsafe to re-run.
func TestReconcileAcceptedSwap_Idempotent(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)

	swapID, err := db.CreateHatSwap(ctx, aliceAssignmentID, bobAssignmentID, aliceID, bobID)
	require.NoError(t, err)
	require.NoError(t, db.ExecuteSwap(ctx, swapID))

	// First apply succeeds.
	res1, err := db.ReconcileAcceptedSwap(ctx, swapID, true)
	require.NoError(t, err)
	assert.Empty(t, res1.RequesterDrift, "first apply on a non-drifted swap is a no-op (drift already empty)")
	assert.Empty(t, res1.TargetDrift)

	// Second apply on the same swap is also a no-op (idempotent).
	res2, err := db.ReconcileAcceptedSwap(ctx, swapID, true)
	require.NoError(t, err)
	assert.Empty(t, res2.RequesterDrift)
	assert.Empty(t, res2.TargetDrift)
}

// TestReconcileAcceptedSwap_NonAcceptedRefuses pins the status
// guard. A pending swap has not been executed yet — reconciling
// it would prematurely apply the captured pair before the user
// accepts. The function must refuse.
func TestReconcileAcceptedSwap_NonAcceptedRefuses(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	aliceAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)

	swapID, err := db.CreateHatSwap(ctx, aliceAssignmentID, bobAssignmentID, aliceID, bobID)
	require.NoError(t, err)

	_, err = db.ReconcileAcceptedSwap(ctx, swapID, false)
	require.ErrorIs(t, err, ErrSwapNotPending, "only accepted swaps can be reconciled")
}

// TestReconcileAcceptedSwap_NotFound pins the missing-swap case.
// The CLI surfaces a clear error rather than silently no-op'ing.
func TestReconcileAcceptedSwap_NotFound(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	_, err := db.ReconcileAcceptedSwap(ctx, "no-such-swap", false)
	require.ErrorIs(t, err, ErrSwapNotFound)
}

// TestReconcileAllAcceptedSwaps_WalksAndReports pins the bulk
// shape: the function returns one result per accepted swap in
// created_at order. Two drifts across two swaps produce two
// results; the healthy swap produces an empty drift.
func TestReconcileAllAcceptedSwaps_WalksAndReports(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	baseDate := time.Now().AddDate(0, 0, 7)
	// Swap 1 (drifted): Alice ↔ Bob.
	aliceAssignmentID1, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobAssignmentID1, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)
	swapID1, err := db.CreateHatSwap(ctx, aliceAssignmentID1, bobAssignmentID1, aliceID, bobID)
	require.NoError(t, err)
	require.NoError(t, db.ExecuteSwap(ctx, swapID1))

	// Drift swap 1: stomp Bob's row back to Bob.
	_, err = db.ExecContext(ctx,
		`UPDATE rota_assignments SET member_id = ? WHERE id = ?`,
		bobID, bobAssignmentID1)
	require.NoError(t, err)

	// Swap 2 (clean): Carol ↔ Dave — set up after a tick so the
	// created_at order is deterministic.
	carolID, err := db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)
	daveID, err := db.AddTeamMember(ctx, "Dave", "dave@example.com", nil)
	require.NoError(t, err)
	time.Sleep(10 * time.Millisecond)
	carolAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 2).Format("2006-01-02"), carolID, false, nil)
	require.NoError(t, err)
	daveAssignmentID, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 3).Format("2006-01-02"), daveID, false, nil)
	require.NoError(t, err)
	swapID2, err := db.CreateHatSwap(ctx, carolAssignmentID, daveAssignmentID, carolID, daveID)
	require.NoError(t, err)
	require.NoError(t, db.ExecuteSwap(ctx, swapID2))

	results, err := db.ReconcileAllAcceptedSwaps(ctx, false)
	require.NoError(t, err)
	require.Len(t, results, 2)
	assert.Equal(t, swapID1, results[0].SwapID, "results must be ordered by created_at")
	assert.NotEmpty(t, results[0].TargetDrift, "drifted swap must report drift")
	assert.Equal(t, swapID2, results[1].SwapID)
	assert.Empty(t, results[1].RequesterDrift, "clean swap must produce empty drift lists")
	assert.Empty(t, results[1].TargetDrift)

	// Apply the bulk reconcile. The drift list on each result now
	// describes what WAS applied (the same shape as the dry-run
	// report — the list is the planned change set, and apply=true
	// confirms it landed).
	applied, err := db.ReconcileAllAcceptedSwaps(ctx, true)
	require.NoError(t, err)
	require.Len(t, applied, 2)
	assert.NotEmpty(t, applied[0].TargetDrift, "swap 1 was drifted before apply; the report describes what was just applied")
	assert.Empty(t, applied[1].RequesterDrift)
	assert.Empty(t, applied[1].TargetDrift)

	// Re-running reconcile on the now-applied swaps reports no
	// drift (idempotency invariant). Without this, the CLI's
	// `--all` flag would be unsafe to re-run.
	postApply, err := db.ReconcileAllAcceptedSwaps(ctx, false)
	require.NoError(t, err)
	for _, r := range postApply {
		assert.Empty(t, r.RequesterDrift, "idempotency: re-running reconcile after apply must report zero drift")
		assert.Empty(t, r.TargetDrift)
	}

	// Verify swap 1's rows are repaired on disk.
	got1Req, err := db.GetAssignmentByID(ctx, aliceAssignmentID1)
	require.NoError(t, err)
	assert.Equal(t, bobID, got1Req.MemberID, "swap 1 requester row should be Bob after apply")
	assert.True(t, got1Req.IsSwapped)
	got1Tgt, err := db.GetAssignmentByID(ctx, bobAssignmentID1)
	require.NoError(t, err)
	assert.Equal(t, aliceID, got1Tgt.MemberID, "swap 1 target row should be Alice after apply")
	assert.True(t, got1Tgt.IsSwapped)
}
