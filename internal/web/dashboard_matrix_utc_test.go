package web

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestGetUpcomingPresenceFrom_StartsOnTheUTCDay pins the matrix's
// first column on the UTC day. Every other date in the app is the UTC
// day — the "is today" flag, the leave rules, the WFH service — so
// the presence list has to start there too.
//
// The instant below is 2026-01-02T20:00Z expressed in a UTC+05:00
// zone: the wall clock there reads 2026-01-03, so a builder that
// formats the day in the start's own zone starts the matrix on
// tomorrow's date and today's column goes missing.
func TestGetUpcomingPresenceFrom_StartsOnTheUTCDay(t *testing.T) {
	ctx := context.Background()
	_, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	start := time.Date(2026, 1, 2, 20, 0, 0, 0, time.UTC).In(time.FixedZone("UTC+5", 5*60*60))

	members, err := h.db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	presence, err := h.getUpcomingPresenceFrom(ctx, start, members)
	require.NoError(t, err)
	require.NotEmpty(t, presence)
	require.Equal(t, "2026-01-02", presence[0].DateISO,
		"the presence list must start on the UTC day, not the start's own zone")
}
