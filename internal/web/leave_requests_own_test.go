package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLeaveRequests_PutsTheReadersOwnFirst checks that the page
// leads with the reader's own requests. Most visits to the page are
// about the reader's own leave, not the team's, and the names had to
// be read down the table to find it.
func TestLeaveRequests_PutsTheReadersOwnFirst(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupGuidanceHandler(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)

	// The reader's own request, and one from a colleague.
	mine := createTestProposal(t, db, aliceID, "2027-03-01", "2027-03-02")
	theirs := createTestProposal(t, db, bobID, "2027-04-01", "2027-04-02")

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/requests", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveRequests(rr, req)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	assert.Contains(t, body, "Your requests",
		"the reader's own requests must have their own section")
	assert.Regexp(t, `Everyone else.{1,8}s requests`, body,
		"the team's requests must have their own section")

	// The reader's request comes before the colleague's.
	mineIdx := strings.Index(body, `id="request-`+mine+`"`)
	theirsIdx := strings.Index(body, `id="request-`+theirs+`"`)
	require.NotEqual(t, -1, mineIdx, "the reader's request must be listed")
	require.NotEqual(t, -1, theirsIdx, "the colleague's request must be listed")
	assert.Less(t, mineIdx, theirsIdx,
		"the reader's own request must come first")
}
