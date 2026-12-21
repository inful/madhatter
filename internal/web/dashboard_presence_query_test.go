package web

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPresenceSources_MatchThePerDayQueries pins the equivalence of
// the window-wide grouping and the per-day queries it replaced.
//
// The dashboard used to ask for one day at a time — three queries per
// day of the matrix. The grouping loads each source once and buckets
// it by date; this test asserts the buckets hold exactly what the
// per-day queries returned.
func TestPresenceSources_MatchThePerDayQueries(t *testing.T) {
	db, err := database.New(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctx := context.Background()
	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	h, err := NewHandlerConfig(HandlerConfig{
		DB:             db,
		AuthManager:    &auth.AuthManager{},
		AuthMiddleware: &auth.Middleware{},
		Development:    true,
	})
	require.NoError(t, err)

	// Three business days: the WFH row the fixture creates goes on one
	// of them, and the data layer refuses a weekend request.
	days := testutil.NextBusinessDays(time.Now().UTC(), 3)
	day1 := days[0].Format("2006-01-02")
	day2 := days[1].Format("2006-01-02")
	day3 := days[2].Format("2006-01-02")

	// Assignments on three days.
	for _, d := range []string{day1, day2, day3} {
		_, addErr := db.CreateRotaAssignment(ctx, d, aliceID, false, nil)
		require.NoError(t, addErr)
	}

	// A leave covering two days, and one covering a single day.
	_, err = db.CreateLeaveRecord(ctx, bobID, day1, day2, database.LeaveTypeLeave)
	require.NoError(t, err)

	// WFH rows on two days.
	_, err = db.CreateWFHRequest(ctx, aliceID, day3)
	require.NoError(t, err)

	// --- assignments ---
	byDate, err := h.assignmentsByDate(ctx, day1, day3)
	require.NoError(t, err)
	for _, d := range []string{day1, day2, day3} {
		want, wantErr := db.GetAssignmentsByDate(ctx, d)
		require.NoError(t, wantErr)
		got := byDate[d]
		require.Len(t, got, len(want), "assignments for %s", d)
		for i := range want {
			assert.Equal(t, want[i].ID, got[i].ID)
		}
	}

	// --- leave ---
	leavesByDate, err := h.leavesByDate(ctx,
		time.Now().UTC().Truncate(24*time.Hour),
		time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 20))
	require.NoError(t, err)
	for _, d := range []string{day1, day2, day3} {
		want, wantErr := db.GetLeaveByDate(ctx, d)
		require.NoError(t, wantErr)
		got := leavesByDate[d]
		require.Len(t, got, len(want), "leaves for %s", d)
		for i := range want {
			assert.Equal(t, want[i].ID, got[i].ID)
		}
	}

	// --- WFH ---
	wfhByDate, err := h.wfhByDate(ctx, day1, day3)
	require.NoError(t, err)
	for _, d := range []string{day1, day2, day3} {
		want, wantErr := db.GetWFHRequestsByDate(ctx, d)
		require.NoError(t, wantErr)
		got := wfhByDate[d]
		require.Len(t, got, len(want), "wfh requests for %s", d)
		for i := range want {
			assert.Equal(t, want[i].ID, got[i].ID)
		}
	}
}
