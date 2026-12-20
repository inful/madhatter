package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEmptyStates_StayNeutral checks that an empty state is not
// dressed as good news. Green reads as success, and a reader skims
// past it as if something had completed — so the empty-state
// notices carry a marker class, the stylesheet keeps them a neutral
// grey-blue, and the festive rule leaves them alone.
func TestEmptyStates_StayNeutral(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	h := newSwapHandler(t, db)

	// No WFH requests: the page shows its empty state.
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/wfh", nil)
	req = withUser(req, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleWFHList(rr, req)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	assert.Contains(t, body, "You have no WFH requests yet",
		"the page must show its empty state")
	assert.Contains(t, body, `class="notification is-info is-light empty-notice"`,
		"the empty-state notice must carry the marker class")

	// The rules live in the base stylesheet (they used to be inline
	// in the page).
	css := readBaseCSS(t)
	assert.Contains(t, css, ".notification.is-info.is-light.empty-notice",
		"the stylesheet must keep the empty-state notice neutral")
	// The festive rule repaints every informational notice green in
	// December. It has to except the empty ones, or the neutral rule
	// loses: the festive selector carries four classes and an
	// element, which outranks the neutral rule's four classes.
	assert.Contains(t, css, ".notification.is-info.is-light:not(.empty-notice)",
		"the festive rule must leave the empty-state notices alone")
}
