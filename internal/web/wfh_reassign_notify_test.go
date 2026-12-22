package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/notify"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/inful/madhatter/internal/wfh"
	"github.com/stretchr/testify/require"
)

// recordingNotifier records the WFH state-change events so a test can
// count them and read the day they carry.
type recordingNotifier struct {
	mu     sync.Mutex
	events []notify.WFHEvent
}

func (n *recordingNotifier) WFHStateChanged(_ context.Context, e notify.WFHEvent) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.events = append(n.events, e)
}

func (n *recordingNotifier) SwapRequested(_ context.Context, _ notify.SwapEvent)  {}
func (n *recordingNotifier) SwapAccepted(_ context.Context, _ notify.SwapEvent)   {}
func (n *recordingNotifier) SwapRejected(_ context.Context, _ notify.SwapEvent)   {}
func (n *recordingNotifier) SwapCancelled(_ context.Context, _ notify.SwapEvent)  {}
func (n *recordingNotifier) CoverAssigned(_ context.Context, _ notify.CoverEvent) {}
func (n *recordingNotifier) UserPendingApproval(_ context.Context, _ notify.UserPendingApprovalEvent) {
}
func (n *recordingNotifier) LeaveApproved(_ context.Context, _ notify.LeaveEvent) {}
func (n *recordingNotifier) LeaveDenied(_ context.Context, _ notify.LeaveEvent)   {}

// TestHandleWFHAdminReassign_NotifiesOnceWithTheRealDate pins the
// reassign's notification: the service already tells both sides what
// happened, with the day the WFH is actually for. The handler fired a
// second copy on top of it, hard-coded to today — so the replacement
// member got "your WFH request for TODAY has been approved" for a day
// a month away, next to the correct email.
func TestHandleWFHAdminReassign_NotifiesOnceWithTheRealDate(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	admin, err := db.GetQueries().CreateActiveUser(ctx,
		activeUserParams("reassign-admin", "admin@example.com", "Admin", 1))
	require.NoError(t, err)

	// The assigned day is a month out: the reassign is about that day,
	// not about today.
	date := testutil.NextBusinessDay(time.Now().UTC().AddDate(0, 0, 30)).Format("2006-01-02")
	_, err = db.ExecContext(ctx,
		`INSERT INTO wfh_requests (id, member_id, date, status, origin, is_recurring) VALUES (?, ?, ?, ?, 'assigned', 0)`,
		"wfh-assigned", aliceID, date, database.WFHStatusApproved)
	require.NoError(t, err)

	rec := &recordingNotifier{}
	svc := wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
		MinOnsiteAbsolute:   1,
		MaxDaysPerPeriod:    2,
		PeriodDays:          7,
		PeriodAnchor:        "2026-01-05",
		SettlementDays:      2,
		RequestHorizonDays:  90,
	})
	svc.SetNotifier(rec)

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)
	h.wfhService = svc
	h.notifier = rec

	body := url.Values{"replacement_member_id": {bobID}}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/admin/wfh/wfh-assigned/reassign", strings.NewReader(body.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withAdminContext(req, admin.ID)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", "wfh-assigned")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))

	rr := httptest.NewRecorder()
	h.handleWFHAdminReassign(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())

	require.Len(t, rec.events, 2,
		"the service's two events are the whole story: no third copy from the handler")
	for _, e := range rec.events {
		require.Equal(t, date, e.Date,
			"the notification must carry the day's date, not today's")
	}
}
