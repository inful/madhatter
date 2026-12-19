package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMenu_ShowsWaitingLeaveCount checks that the menu carries the
// number of leave requests waiting for a decision. Without it an
// admin has to open the queue to find out whether there is anything
// in it.
func TestMenu_ShowsWaitingLeaveCount(t *testing.T) {
	db, cleanup := setupRouteAuditDB(t)
	defer cleanup()
	ctx := context.Background()

	h, sessionManager := newRouteAuditHandler(t, db)
	adminSession, _ := seedAdminAndPendingUser(t, db, sessionManager)

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// Two requests waiting for a decision, one already decided.
	for range 2 {
		_, err = db.CreateLeaveProposal(ctx, database.LeaveProposal{
			MemberID:  memberID,
			StartDate: "2026-01-05",
			EndDate:   "2026-01-06",
			LeaveType: database.LeaveTypeLeave,
			Status:    database.LeaveProposalStatusProposed,
		})
		require.NoError(t, err)
	}
	_, err = db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  memberID,
		StartDate: "2026-01-07",
		EndDate:   "2026-01-08",
		LeaveType: database.LeaveTypeLeave,
		Status:    database.LeaveProposalStatusApproved,
	})
	require.NoError(t, err)

	body := requestAsAdmin(t, h, adminSession, "/leave/requests")
	assert.Contains(t, body, "Approve Leave",
		"the menu must carry the entry the count belongs to")
	assert.Contains(t, body, `<span class="tag is-danger is-small ml-2">2</span>`,
		"the menu must show how many requests are waiting")
}

// TestMenu_NoWaitingLeaveCountWhenTheQueueIsEmpty checks that the
// badge is not drawn when there is nothing waiting: a zero on every
// page is noise.
func TestMenu_NoWaitingLeaveCountWhenTheQueueIsEmpty(t *testing.T) {
	db, cleanup := setupRouteAuditDB(t)
	defer cleanup()

	h, sessionManager := newRouteAuditHandler(t, db)
	adminSession, _ := seedAdminAndPendingUser(t, db, sessionManager)

	body := requestAsAdmin(t, h, adminSession, "/leave/requests")
	assert.Contains(t, body, "Approve Leave",
		"the menu must carry the entry")
	assert.NotContains(t, body, `<span class="tag is-danger is-small ml-2">0</span>`,
		"an empty queue must not put a zero on every page")
}

// requestAsAdmin requests a page with an admin session and returns
// the rendered body.
func requestAsAdmin(t *testing.T, h *Handler, session, path string) string {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: "session_token", Value: session, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	w := httptest.NewRecorder()
	h.Router().ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, "the page must render: %s", w.Body.String())
	return w.Body.String()
}
