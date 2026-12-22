package web

import (
	"context"
	"net/http"
	"testing"

	"github.com/inful/madhatter/internal/notify"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHandleLeaveProposalApprove_QueuesTheNotification pins that the
// proposer hears the outcome.
//
// The browser suite asserted almost nothing about the notifications,
// and the approval path is the one that matters: the row it writes to
// the outbox is what the worker delivers.
func TestHandleLeaveProposalApprove_QueuesTheNotification(t *testing.T) {
	db, cleanup := setupApprovalTestDB(t)
	defer cleanup()
	h, _ := newApprovalHandler(t, db)
	ctx := context.Background()

	memberID, err := db.AddTeamMember(ctx, "Ann", "ann@example.com", nil)
	require.NoError(t, err)
	_, err = db.GetQueries().CreateActiveUser(ctx,
		activeUserParams("admin-leave-notify", "admin-leave-notify@example.com", "Admin", 1))
	require.NoError(t, err)
	proposalID := createTestProposal(t, db, memberID, "2027-03-01", "2027-03-02")

	// The notifier the app wires: the row it writes is what the
	// worker delivers.
	cfg := notify.LoadConfigFromEnv()
	cfg.EnabledChannels = []string{"log"}
	notifier, err := notify.BuildChannelNotifier(db, cfg)
	require.NoError(t, err)
	h.notifier = notifier

	rec := approveProposal(h, proposalID, "admin-leave-notify@example.com", "Admin", true)
	require.Equal(t, http.StatusSeeOther, rec.Code, "body=%s", rec.Body.String())

	rows, err := db.QueryContext(ctx,
		"SELECT event_kind FROM notification_outbox WHERE event_kind = ?", notify.EventLeaveApproved)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	assert.True(t, rows.Next(),
		"the proposer must be told the outcome")
}
