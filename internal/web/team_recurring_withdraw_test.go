package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/inful/madhatter/internal/auth"
	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTeamPage_RemovingAContractualDayWithdrawsTheRow pins that
// removing a contractual WFH day takes the row the materialiser wrote
// with it.
//
// The materialiser only ever inserts: a day that already has a row is
// left alone, so the member's own decision survives. That is right
// for the row the member decided and wrong for the row the ADMIN's
// contract change made obsolete — the member kept a WFH day they no
// longer have, the office counted them as away, and their quota day
// was burned, for a week.
func TestTeamPage_RemovingAContractualDayWithdrawsTheRow(t *testing.T) {
	ctx := context.Background()
	db, err := database.New(":memory:")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	memberID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// Bob works from home on Mondays.
	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, memberID, database.RecurringWFHDays{
		Monday: true,
	}))

	// The materialiser wrote the row for the next Monday.
	monday := nextMondayAfter(time.Now().UTC())
	err = db.CreateApprovedRecurringWFHRequest(ctx, memberID, monday, time.Now().UTC())
	require.NoError(t, err)

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	// The admin unticks Monday.
	form := url.Values{}
	rec := httptest.NewRequestWithContext(ctx, http.MethodPost, "/team/"+memberID+"/recurring-wfh",
		strings.NewReader(form.Encode()))
	rec.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = withUser(rec, "admin@example.com", "Admin", true)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", memberID)
	rec = rec.WithContext(context.WithValue(rec.Context(), chi.RouteCtxKey, routeCtx))
	rr := httptest.NewRecorder()

	h.handleTeamMemberPermanentWFHUpdate(rr, rec)

	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())

	rows, err := db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, database.WFHStatusWithdrawn, rows[0].Status,
		"the row the contract change made obsolete must be withdrawn")
}

// nextMondayAfter returns the date of the next Monday after the given
// day.
func nextMondayAfter(day time.Time) string {
	d := day.UTC().AddDate(0, 0, 1)
	for d.Weekday() != time.Monday {
		d = d.AddDate(0, 0, 1)
	}
	return d.Format("2006-01-02")
}
