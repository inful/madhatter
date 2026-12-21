package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/wfh"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withSwapIDParam sets the chi URL parameter "swapId" on the request
// context, the way the router would for POST /wfh/swap/{swapId}/accept.
func withSwapIDParam(r *http.Request, value string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("swapId", value)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}

// TestHandleWFHSwapAccept_MovesTheDayToTheTarget pins the swap
// acceptance's whole point: accepting a WFH assignment swap gives
// the target the day. Before the fix the handler only flipped the
// swap's status, so the requester kept the assigned day, the target
// got nothing, and both were told the swap was accepted.
func TestHandleWFHSwapAccept_MovesTheDayToTheTarget(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "alice@example.com", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "bob@example.com", "bob@example.com", nil)
	require.NoError(t, err)

	date := time.Now().UTC().AddDate(0, 0, 5).Format("2006-01-02")
	assignedID := "assigned-accept-web"
	_, err = db.ExecContext(ctx,
		`INSERT INTO wfh_requests (id, member_id, date, status, origin)
		 VALUES (?, ?, ?, 'approved', 'assigned')`,
		assignedID, aliceID, date)
	require.NoError(t, err)

	swapID, err := db.CreateWFHAssignmentSwap(ctx, assignedID, bobID, date)
	require.NoError(t, err)

	h := newSwapHandler(t, db)
	h.wfhService = wfh.NewService(db, wfh.Config{Enabled: true, SeatCap: 2, AssignmentEnabled: true})

	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/wfh/swap/"+swapID+"/accept", nil)
	req = withSwapIDParam(req, swapID)
	req = withUser(req, "bob@example.com", "Bob", false)
	rr := httptest.NewRecorder()
	h.handleWFHSwapAccept(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code)
	assert.Contains(t, rr.Header().Get("Location"), "wfh_swap=accepted")

	// The requester's assigned row is withdrawn.
	requesterRow, err := db.GetWFHRequestByID(ctx, assignedID)
	require.NoError(t, err)
	assert.Equal(t, database.WFHStatusWithdrawn, requesterRow.Status)

	// The target holds an approved row for that day.
	targetRow, err := db.GetWFHRequestByMemberAndDate(ctx, bobID, date)
	require.NoError(t, err)
	assert.Equal(t, database.WFHStatusApproved, targetRow.Status)
	assert.Equal(t, "swap", targetRow.Origin)

	// The swap is accepted.
	swap, err := db.GetWFHAssignmentSwapByID(ctx, swapID)
	require.NoError(t, err)
	assert.Equal(t, string(database.WFHSwapStatusAccepted), swap.Status)
}

// TestHandleWFHSwapAccept_OnlyTheTargetCanAccept is the safety net
// for the mutation the accept now performs: a request that is not
// from the swap's target is refused, and the requester keeps their
// day.
func TestHandleWFHSwapAccept_OnlyTheTargetCanAccept(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "alice@example.com", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "bob@example.com", "bob@example.com", nil)
	require.NoError(t, err)

	date := time.Now().UTC().AddDate(0, 0, 5).Format("2006-01-02")
	assignedID := "assigned-accept-web-guard"
	_, err = db.ExecContext(ctx,
		`INSERT INTO wfh_requests (id, member_id, date, status, origin)
		 VALUES (?, ?, ?, 'approved', 'assigned')`,
		assignedID, aliceID, date)
	require.NoError(t, err)

	swapID, err := db.CreateWFHAssignmentSwap(ctx, assignedID, bobID, date)
	require.NoError(t, err)

	h := newSwapHandler(t, db)
	h.wfhService = wfh.NewService(db, wfh.Config{Enabled: true, SeatCap: 2, AssignmentEnabled: true})

	// Alice is the requester, not the target.
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/wfh/swap/"+swapID+"/accept", nil)
	req = withSwapIDParam(req, swapID)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleWFHSwapAccept(rr, req)

	assert.Equal(t, http.StatusForbidden, rr.Code, "only the target can accept")

	// Nothing moved.
	requesterRow, err := db.GetWFHRequestByID(ctx, assignedID)
	require.NoError(t, err)
	assert.Equal(t, database.WFHStatusApproved, requesterRow.Status)

	swap, err := db.GetWFHAssignmentSwapByID(ctx, swapID)
	require.NoError(t, err)
	assert.Equal(t, string(database.WFHSwapStatusPending), swap.Status)
}

// TestHandleWFHSwapAccept_TargetAlreadyHasTheDay pins the conflict
// path: the target picked up a WFH for that day in the meantime, so
// the swap cannot be accepted and the requester keeps their day.
func TestHandleWFHSwapAccept_TargetAlreadyHasTheDay(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "alice@example.com", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "bob@example.com", "bob@example.com", nil)
	require.NoError(t, err)

	date := time.Now().UTC().AddDate(0, 0, 5).Format("2006-01-02")
	assignedID := "assigned-accept-web-conflict"
	_, err = db.ExecContext(ctx,
		`INSERT INTO wfh_requests (id, member_id, date, status, origin)
		 VALUES (?, ?, ?, 'approved', 'assigned')`,
		assignedID, aliceID, date)
	require.NoError(t, err)

	_, err = db.ExecContext(ctx,
		`INSERT INTO wfh_requests (id, member_id, date, status, origin)
		 VALUES (?, ?, ?, 'approved', 'ad_hoc')`,
		"bob-own-web-row", bobID, date)
	require.NoError(t, err)

	swapID, err := db.CreateWFHAssignmentSwap(ctx, assignedID, bobID, date)
	require.NoError(t, err)

	h := newSwapHandler(t, db)
	h.wfhService = wfh.NewService(db, wfh.Config{Enabled: true, SeatCap: 2, AssignmentEnabled: true})

	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/wfh/swap/"+swapID+"/accept", nil)
	req = withSwapIDParam(req, swapID)
	req = withUser(req, "bob@example.com", "Bob", false)
	rr := httptest.NewRecorder()
	h.handleWFHSwapAccept(rr, req)

	assert.Equal(t, http.StatusConflict, rr.Code,
		"the target already has a WFH that day, so the swap cannot be accepted")

	// The requester keeps their day and the swap is still pending.
	requesterRow, err := db.GetWFHRequestByID(ctx, assignedID)
	require.NoError(t, err)
	assert.Equal(t, database.WFHStatusApproved, requesterRow.Status)

	swap, err := db.GetWFHAssignmentSwapByID(ctx, swapID)
	require.NoError(t, err)
	assert.Equal(t, string(database.WFHSwapStatusPending), swap.Status)
}
