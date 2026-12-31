package wfh

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGetPendingForSettlement_SkipsDaysThatHavePassed pins that the
// settlement does not decide a request for a day that is already
// gone.
//
// The settlement builds a day's cohort from TODAY's leave and WFH
// data, so a request for a day three weeks ago would be decided with
// the wrong information: it would rewrite a day that has already
// happened and spend that period's quota on it.
//
// The row stays pending. The past-period purge removes it with the
// rest of that period's rows.
func TestGetPendingForSettlement_SkipsDaysThatHavePassed(t *testing.T) {
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// The future day has to be a business day on every day of the
	// week: the data layer refuses a weekend request, so a date that
	// landed on one made the request below fail instead of the
	// settlement being tested. Two days on from the next business day
	// lands on a weekend on Thursdays and Fridays.
	today := testutil.NextBusinessDay(time.Now().UTC())
	past := today.AddDate(0, 0, -7)
	pastDate := past.Format("2006-01-02")
	future := testutil.NextBusinessDays(today, 3)[2]
	futureDate := future.Format("2006-01-02")

	// The row for the past day is created for a future day and then
	// back-dated: that is what a request that was never settled looks
	// like when the server was down on the day it was filed.
	pastReq, err := db.CreateWFHRequest(ctx, memberID, futureDate)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "UPDATE wfh_requests SET date = ? WHERE id = ?", pastDate, pastReq.ID)
	require.NoError(t, err)

	futureReq, err := db.CreateWFHRequest(ctx, memberID, futureDate)
	require.NoError(t, err)

	pending, err := db.GetPendingForSettlement(ctx, future.AddDate(0, 0, 7).Format("2006-01-02"))
	require.NoError(t, err)

	require.Len(t, pending, 1, "only the request for a day that has not passed is settled")
	assert.Equal(t, futureReq.ID, pending[0].ID)

	// The row for the past day is still on file: it was not decided,
	// it was left alone.
	pastRows, err := db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	require.Len(t, pastRows, 2)
	assert.Equal(t, database.WFHStatusPending, pastRows[0].Status,
		"a request for a day that has passed stays pending")
}
