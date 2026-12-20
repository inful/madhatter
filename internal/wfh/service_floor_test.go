package wfh

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSettle_PermanentRemoteMembersDoNotInflateTheFloor pins the
// pool contract for the settlement. Six of the ten members never come
// on site, so the pool of people who could be in the office is four
// and the floor is a floor on those four.
//
// The permanently-remote members have materialized recurring rows for
// the date, so before the fix their six approved rows were subtracted
// from the ten active members and the floor was computed against all
// ten: every voluntary request was denied with "coverage would drop
// below the minimum" even though two people could be away.
func TestSettle_PermanentRemoteMembersDoNotInflateTheFloor(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	cfg := quotaTestConfig()
	cfg.MinOnsitePercentage = 50
	cfg.MinOnsiteAbsolute = 1
	svc := NewService(db, cfg)

	// Ten members: the first four could be in the office, the other
	// six never come on site.
	names := []string{"Alice", "Bob", "Carol", "Dave", "Erin", "Frank", "Grace", "Heidi", "Ivan", "Judy"}
	var alice string
	for i, name := range names {
		id, err := db.AddTeamMember(ctx, name, fmt.Sprintf("member%d@example.com", i), nil)
		require.NoError(t, err)
		if i == 0 {
			alice = id
		}
		if i >= 4 {
			require.NoError(t, db.SetTeamMemberPermanentWFH(ctx, id, true))
		}
	}

	date := pickerFutureDate(t, 3)
	target, err := time.Parse("2006-01-02", date)
	require.NoError(t, err)

	// The materializer creates the permanent members' recurring rows
	// for the date — the same rows a real deployment has.
	inserted, err := svc.EnsureRecurringMaterialized(ctx, time.Now().UTC(), target)
	require.NoError(t, err)
	require.Positive(t, inserted, "the permanent members must have their recurring rows")

	// Alice — one of the four who could be in the office — asks for
	// WFH that day.
	_, err = db.CreateWFHRequest(ctx, alice, date)
	require.NoError(t, err)

	require.NoError(t, svc.SettlePendingRequests(ctx))

	rows, err := db.GetWFHRequestsByDate(ctx, date)
	require.NoError(t, err)
	var aliceRow *database.WFHRequest
	for i := range rows {
		if rows[i].MemberID == alice {
			aliceRow = &rows[i]
		}
	}
	require.NotNil(t, aliceRow, "Alice's request must be on disk")
	assert.Equal(t, database.WFHStatusApproved, aliceRow.Status,
		"the permanently-remote members must not eat the pool's capacity")
}

// TestSettle_FloorIsComputedAgainstThePool pins the floor itself:
// the pool is the active members minus the permanently-remote ones,
// and the floor is the percentage of that pool.
func TestSettle_FloorIsComputedAgainstThePool(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	cfg := quotaTestConfig()
	cfg.MinOnsitePercentage = 50
	cfg.MinOnsiteAbsolute = 1
	svc := NewService(db, cfg)

	for i, name := range []string{"Alice", "Bob", "Carol", "Dave", "Erin"} {
		id, err := db.AddTeamMember(ctx, name, fmt.Sprintf("member%d@example.com", i), nil)
		require.NoError(t, err)
		if i >= 3 {
			require.NoError(t, db.SetTeamMemberPermanentWFH(ctx, id, true))
		}
	}

	date := pickerFutureDate(t, 1)
	cohort, err := svc.NewCohort(ctx, date)
	require.NoError(t, err)

	assert.Equal(t, 3, cohort.PoolSize(),
		"five active members minus the two who never come on site")
	assert.Equal(t, 2, svc.MinOnsiteCount(cohort.PoolSize()),
		"the floor is 50% of the pool of three, rounded up")
}

// TestAssignWFHForDate_DoesNotGoBelowTheFloor pins the picker's floor
// guard. The office must never be emptied below the on-site floor —
// not even when the seat cap sits below the floor. The picker stops at
// the floor: the cap is a maximum, the floor is a minimum.
func TestAssignWFHForDate_DoesNotGoBelowTheFloor(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	cfg := pickerTestConfig()
	cfg.SeatCap = 1 // below the floor of two
	cfg.MinOnsitePercentage = 50
	cfg.MinOnsiteAbsolute = 1
	svc := NewService(db, cfg)

	for _, name := range []string{"Alice", "Bob", "Carol", "Dave"} {
		seedPickerMember(t, ctx, db, name, name+"@example.com")
	}

	date := pickerFutureDate(t, 1)
	require.NoError(t, svc.AssignWFHForDate(ctx, date))

	cohort, err := svc.NewCohort(ctx, date)
	require.NoError(t, err)
	assert.Equal(t, 4, cohort.PoolSize())
	assert.Equal(t, 2, svc.MinOnsiteCount(cohort.PoolSize()),
		"the floor is 50% of the pool of four, rounded up")
	assert.GreaterOrEqual(t, len(cohort.OnSite()), 2,
		"the picker must not leave the office below the on-site floor")
}

// TestConfigValidate_SeatCapUnderTheFloorIsRefused pins the
// fail-fast for a seat cap below the on-site floor: the cap would
// empty the office. The pool size is optional — the caller that knows
// it (the picker) passes it, so the percentage half of the floor is
// checked too.
func TestConfigValidate_SeatCapUnderTheFloorIsRefused(t *testing.T) {
	// The floor config: 50% of the on-site-eligible pool, at least 1.
	floorConfig := func() Config {
		cfg := pickerTestConfig()
		cfg.MinOnsitePercentage = 50
		cfg.MinOnsiteAbsolute = 1
		return cfg
	}

	t.Run("cap under the floor for the pool is refused", func(t *testing.T) {
		cfg := floorConfig()
		cfg.SeatCap = 2
		err := cfg.Validate(10)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "SeatCap")
	})
	t.Run("cap at the floor for the pool is accepted", func(t *testing.T) {
		cfg := floorConfig()
		cfg.SeatCap = 2
		require.NoError(t, cfg.Validate(4))
	})
	t.Run("no pool size checks the absolute floor only", func(t *testing.T) {
		cfg := floorConfig()
		cfg.SeatCap = 1
		require.NoError(t, cfg.Validate())

		cfg.SeatCap = 0
		require.NoError(t, cfg.Validate(), "no seat cap means no picker")
	})
	t.Run("cap under the absolute floor is refused", func(t *testing.T) {
		cfg := floorConfig()
		cfg.SeatCap = 1
		cfg.MinOnsiteAbsolute = 2
		err := cfg.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "SeatCap")
	})
}
