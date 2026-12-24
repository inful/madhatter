package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/inful/madhatter/internal/notify"
	"github.com/stretchr/testify/require"
)

// TestSwapAPI_CreateSwapTellsTheTarget pins that a swap created
// through the REST API reaches the colleague whose day it is.
//
// The web fires the swap notifications; the API fired none of them,
// so a swap asked for through the API sat in the queue in silence:
// the target never heard a swap was waiting for them, and when they
// accepted it the requester never heard that it was done.
func TestSwapAPI_CreateSwapTellsTheTarget(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	sessionToken, err := server.createTestSession(ctx)
	require.NoError(t, err)

	_, err = server.db.AddTeamMember(ctx, "Test User", "test@example.com", nil)
	require.NoError(t, err)
	_, err = server.db.AddTeamMember(ctx, "Target", "target@example.com", nil)
	require.NoError(t, err)

	member, err := server.db.GetMemberByEmail(ctx, "test@example.com")
	require.NoError(t, err)
	target, err := server.db.GetMemberByEmail(ctx, "target@example.com")
	require.NoError(t, err)

	baseDate := time.Now().UTC().AddDate(0, 0, 7)
	a1, err := server.db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), member.ID, false, nil)
	require.NoError(t, err)
	a2, err := server.db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), target.ID, false, nil)
	require.NoError(t, err)

	api := humatest.Wrap(t, server.api)
	resp := api.Post(
		"/api/v1/swaps",
		map[string]string{
			"requester_assignment_id": a1,
			"target_assignment_id":    a2,
		},
		"Cookie: session_token="+sessionToken,
	)
	require.Equal(t, http.StatusOK, resp.Code, "body: %s", resp.Body.String())

	rows, err := server.db.QueryContext(ctx,
		"SELECT event_kind, recipient FROM notification_outbox WHERE event_kind = ?",
		notify.EventSwapRequested)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	require.True(t, rows.Next(),
		"the colleague whose day it is must be told that a swap is waiting for them")
}

// TestSwapAPI_AcceptSwapTellsTheRequester pins that the other half
// of the swap lifecycle reaches the requester: they asked for the
// swap, and they must hear that it was accepted.
func TestSwapAPI_AcceptSwapTellsTheRequester(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	sessionToken, err := server.createTestSession(ctx)
	require.NoError(t, err)

	_, err = server.db.AddTeamMember(ctx, "Test User", "test@example.com", nil)
	require.NoError(t, err)
	_, err = server.db.AddTeamMember(ctx, "Target", "target@example.com", nil)
	require.NoError(t, err)

	member, err := server.db.GetMemberByEmail(ctx, "test@example.com")
	require.NoError(t, err)
	target, err := server.db.GetMemberByEmail(ctx, "target@example.com")
	require.NoError(t, err)

	baseDate := time.Now().UTC().AddDate(0, 0, 7)
	a1, err := server.db.CreateRotaAssignment(ctx, baseDate.Format("2006-01-02"), member.ID, false, nil)
	require.NoError(t, err)
	a2, err := server.db.CreateRotaAssignment(ctx, baseDate.AddDate(0, 0, 1).Format("2006-01-02"), target.ID, false, nil)
	require.NoError(t, err)

	api := humatest.Wrap(t, server.api)
	resp := api.Post(
		"/api/v1/swaps",
		map[string]string{
			"requester_assignment_id": a1,
			"target_assignment_id":    a2,
		},
		"Cookie: session_token="+sessionToken,
	)
	require.Equal(t, http.StatusOK, resp.Code, "body: %s", resp.Body.String())

	swaps, err := server.db.GetSwapsForMember(ctx, target.ID)
	require.NoError(t, err)
	require.Len(t, swaps, 1, "the swap is waiting for the target")

	// The target accepts. The API resolves the member from the
	// session, so the target's own session is needed: the requester's
	// session cannot accept their own swap.
	targetSession := sessionTokenFor(t, server, "target@example.com", false)

	resp = api.Post("/api/v1/swaps/"+swaps[0].ID+"/accept", map[string]string{},
		"Cookie: session_token="+targetSession)
	require.Equal(t, http.StatusOK, resp.Code, "body: %s", resp.Body.String())

	rows, err := server.db.QueryContext(ctx,
		"SELECT event_kind, recipient FROM notification_outbox WHERE event_kind = ?",
		notify.EventSwapAccepted)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	require.True(t, rows.Next(),
		"the requester must be told that their swap was accepted")
}
