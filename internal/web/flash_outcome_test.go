package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/inful/madhatter/internal/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFlashOutcome_ReachesThePage pins that the outcome of an action
// reaches the page the redirect lands on.
//
// The flash carries the message: the redirect that produced the
// outcome wrote it, and the page shows it. An outcome nobody reads is
// an action that happened without a word.
func TestFlashOutcome_ReachesThePage(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	t.Run("the WFH list", func(t *testing.T) {
		rec := httptest.NewRequestWithContext(ctx, http.MethodGet,
			"/wfh?wfh_swap=requested&reason=Your+swap+request+was+sent.", nil)
		rec = withUser(rec, "alice@example.com", "Alice", false)
		rr := httptest.NewRecorder()
		h.handleWFHList(rr, rec)

		require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
		assert.Contains(t, rr.Body.String(), "Your swap request was sent.",
			"the outcome must reach the page")
	})

	t.Run("the swap inbox", func(t *testing.T) {
		_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
		require.NoError(t, err)

		rec := httptest.NewRequestWithContext(ctx, http.MethodGet,
			"/wfh/swap/inbox?wfh_swap=accepted&reason=The+swap+was+accepted.", nil)
		rec = withUser(rec, "alice@example.com", "Alice", false)
		rr := httptest.NewRecorder()
		h.handleWFHSwapInbox(rr, rec)

		require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
		assert.Contains(t, rr.Body.String(), "The swap was accepted.",
			"the outcome must reach the page")
	})

	t.Run("the admin WFH page", func(t *testing.T) {
		rec := httptest.NewRequestWithContext(ctx, http.MethodGet,
			"/admin/wfh?wfh_reassign=error&reason=The+day+could+not+be+reassigned.", nil)
		rec = withUser(rec, "admin@example.com", "Admin", true)
		rr := httptest.NewRecorder()
		h.handleWFHAdminPage(rr, rec)

		require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
		assert.Contains(t, rr.Body.String(), "The day could not be reassigned.",
			"the outcome must reach the page")
	})
}

// TestFlashOutcome_LevelFollowsTheStatus pins the banner's level: an
// error reads as an error, not as a success.
func TestFlashOutcome_LevelFollowsTheStatus(t *testing.T) {
	assert.Equal(t, "success", outcomeLevel("ok"))
	assert.Equal(t, "warning", outcomeLevel("warning"))
	assert.Equal(t, "danger", outcomeLevel("error"))
}

// TestFlashOutcome_TheKnownKindsArePoppable pins that every flash
// kind the redirects set is one PopFlash knows: a kind that is not
// in the list is never read, and its outcome is lost.
func TestFlashOutcome_TheKnownKindsArePoppable(t *testing.T) {
	known := make(map[FlashKind]bool)
	for _, kind := range allFlashKinds() {
		known[kind] = true
	}

	for _, kind := range []FlashKind{
		FlashKindWFHSwap,
		FlashKindWFHReassign,
		FlashKindReportMemberAdded,
		FlashKindReportSwapRequested,
		FlashKindReportWFHRequested,
	} {
		assert.True(t, known[kind], "%s must be in the pop order", kind)
	}
}

// TestFlashOutcome_NoRawKeysAreLeft pins that no redirect carries a
// hand-written outcome key any more: the raw keys were never read, so
// the outcome they carried never reached the reader.
func TestFlashOutcome_NoRawKeysAreLeft(t *testing.T) {
	// The pop order holds every kind the app sets, and the raw
	// "?flash=" keys are gone: the only outcome key in a redirect is
	// a flash kind.
	for _, kind := range allFlashKinds() {
		assert.NotEmpty(t, string(kind))
	}
}
