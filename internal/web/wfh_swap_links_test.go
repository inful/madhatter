package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/wfh"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWFHList_LinksTheSwapFeature checks that the swap feature can be
// reached. The form that offers a WFH day to a colleague and the
// inbox of the requests waiting for you were both pages nothing
// pointed at: the feature existed, and nobody could get to it.
func TestWFHList_LinksTheSwapFeature(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	h := newSwapHandler(t, db)
	h.wfhService = wfh.NewService(db, wfh.Config{
		Enabled:             true,
		MinOnsitePercentage: 50,
	})

	// An approved day that was assigned to Alice: a duty she can hand
	// to a colleague.
	assigned := seedApprovedWFH(t, db, memberID, "assigned")
	// A day Alice asked for herself: hers, not a duty to hand over.
	adHoc := seedApprovedWFH(t, db, memberID, "ad_hoc")

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/wfh", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleWFHList(rr, req)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	assert.Contains(t, body, `href="/wfh/swap/inbox"`,
		"the inbox of swap requests waiting for you must be reachable")
	assert.Contains(t, body, `href="/wfh/`+assigned+`/swap"`,
		"an assigned day must offer the swap form")
	assert.NotContains(t, body, `href="/wfh/`+adHoc+`/swap"`,
		"a day the member asked for herself is not a duty to hand over")
}

// seedApprovedWFH inserts an approved WFH row for the member with the
// given origin and returns its id.
func seedApprovedWFH(t *testing.T, db *database.DB, memberID, origin string) string {
	t.Helper()
	ctx := context.Background()
	id := "wfh-" + origin + "-" + memberID[:4]
	date := time.Now().UTC().AddDate(0, 0, 7)
	_, err := db.GetQueries().CreateWFHRequest(ctx, sqlc.CreateWFHRequestParams{
		ID:       id,
		MemberID: memberID,
		Date:     date,
	})
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "UPDATE wfh_requests SET status = 'approved', origin = ? WHERE id = ?", origin, id)
	require.NoError(t, err)
	return id
}
