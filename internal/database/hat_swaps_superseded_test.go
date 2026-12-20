package database

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReconcileAcceptedSwap_SkipsTheSideANewerSwapOwns pins that the
// reconcile of an older swap does not revert a newer one.
//
// Aug 3 = Alice, Aug 10 = Bob. Alice and Bob swap: swap#1 is
// accepted, so Aug 3 is Bob's. Bob now owns Aug 3, so he swaps it
// with Carol's Aug 17: swap#2 is accepted, so Aug 3 is Carol's.
//
// The reconcile of swap#1 used to report the Aug 3 row as drifted
// ("member_id: Carol -> Bob") - a false positive, that "drift" is
// swap#2's legitimate result - and repairing it silently undid
// swap#2's agreement while swap#2's row still said "accepted".
func TestReconcileAcceptedSwap_SkipsTheSideANewerSwapOwns(t *testing.T) {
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
	aliceDay, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobDay, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 7).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)
	carolDay, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 14).Format("2006-01-02"), carolID, false, nil)
	require.NoError(t, err)

	// Swap #1: Alice and Bob trade their days.
	swap1, err := db.CreateHatSwap(ctx, aliceDay, bobDay, aliceID, bobID)
	require.NoError(t, err)
	require.NoError(t, db.ExecuteSwap(ctx, swap1))

	// Swap #2: Bob (who now holds the first day) and Carol trade theirs.
	swap2, err := db.CreateHatSwap(ctx, aliceDay, carolDay, bobID, carolID)
	require.NoError(t, err)
	require.NoError(t, db.ExecuteSwap(ctx, swap2))

	// Make swap #2 the newer one: created_at has a second's
	// resolution, and the test runs both swaps in the same second.
	_, err = db.ExecContext(ctx,
		`UPDATE hat_swaps SET created_at = '2099-01-02 00:00:00', updated_at = '2099-01-02 00:00:00' WHERE id = ?`,
		swap2)
	require.NoError(t, err)

	// The dry run of the older swap must not report the day the newer
	// swap owns as drifted.
	res, err := db.ReconcileAcceptedSwap(ctx, swap1, false)
	require.NoError(t, err)
	assert.True(t, res.RequesterSuperseded, "the older swap's side is owned by the newer swap")
	require.Len(t, res.RequesterDrift, 1)
	assert.Equal(t, "superseded", res.RequesterDrift[0].Field)
	assert.Equal(t, swap2, res.RequesterDrift[0].OldValue)

	// The repair must not revert the newer swap.
	_, err = db.ReconcileAcceptedSwap(ctx, swap1, true)
	require.NoError(t, err)

	got, err := db.GetAssignmentByID(ctx, aliceDay)
	require.NoError(t, err)
	assert.Equal(t, carolID, got.MemberID,
		"the newer swap's result must survive the older swap's repair")
}

// TestReconcileAllAcceptedSwaps_SkipsTheSupersededSide pins the bulk
// form: walking every accepted swap does not report the older swap's
// side as drift either.
func TestReconcileAllAcceptedSwaps_SkipsTheSupersededSide(t *testing.T) {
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
	aliceDay, err := db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), aliceID, false, nil)
	require.NoError(t, err)
	bobDay, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 7).Format("2006-01-02"), bobID, false, nil)
	require.NoError(t, err)
	carolDay, err := db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 14).Format("2006-01-02"), carolID, false, nil)
	require.NoError(t, err)

	swap1, err := db.CreateHatSwap(ctx, aliceDay, bobDay, aliceID, bobID)
	require.NoError(t, err)
	require.NoError(t, db.ExecuteSwap(ctx, swap1))

	swap2, err := db.CreateHatSwap(ctx, aliceDay, carolDay, bobID, carolID)
	require.NoError(t, err)
	require.NoError(t, db.ExecuteSwap(ctx, swap2))

	_, err = db.ExecContext(ctx,
		`UPDATE hat_swaps SET created_at = '2099-01-02 00:00:00', updated_at = '2099-01-02 00:00:00' WHERE id = ?`,
		swap2)
	require.NoError(t, err)

	results, err := db.ReconcileAllAcceptedSwaps(ctx, false)
	require.NoError(t, err)
	require.Len(t, results, 2)

	assert.Equal(t, swap1, results[0].SwapID)
	assert.True(t, results[0].RequesterSuperseded)
	for _, d := range results[0].RequesterDrift {
		assert.NotEqual(t, "member_id", d.Field, "a side a newer swap owns is not drift")
	}

	assert.Equal(t, swap2, results[1].SwapID)
	assert.False(t, results[1].RequesterSuperseded)
}
