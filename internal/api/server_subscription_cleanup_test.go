package api

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/web"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestServer_DailyCleanupReapsStaleSubscriptions pins that the daily
// cleanup removes the calendar subscriptions nobody polls any more.
//
// Every other table that grows has a reaper in the daily cleanup — the
// outbox, the sessions, the API tokens, the leave records, the leave
// proposals, the rota assignments, the WFH requests, the co-presence
// rows. The calendar subscriptions had none: the only thing that
// removed them was the admin's cleanup button on the subscriptions
// page, so the table grew for the life of the deployment.
//
// Every row in it is a live public URL: the token is the only thing
// that authenticates the feed.
func TestServer_DailyCleanupReapsStaleSubscriptions(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()
	// The server sets its cleanup context when the services start;
	// the test drives the cleanup directly.
	server.cleanupCtx = context.Background()

	ctx := context.Background()
	memberID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	token, err := server.db.CreateCalendarSubscription(ctx, memberID)
	require.NoError(t, err)

	// The subscription was created long ago and never polled.
	stale := time.Now().UTC().AddDate(0, 0, -web.StaleSubscriptionDays-1).Format("2006-01-02 15:04:05")
	_, err = server.db.ExecContext(ctx,
		"UPDATE calendar_subscriptions SET created_at = ?, last_used_at = NULL WHERE token = ?",
		stale, token)
	require.NoError(t, err)

	server.runDailyCleanup()

	subs, err := server.db.GetAllSubscriptions(ctx)
	require.NoError(t, err)
	for _, s := range subs {
		assert.NotEqual(t, token, s.Token,
			"the daily cleanup must reap the subscription nobody polls")
	}
}
