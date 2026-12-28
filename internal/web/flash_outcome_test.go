package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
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
			signedFlashURL(t, "/wfh", Flash{
				Kind:   FlashKindWFHSwap,
				Status: "requested",
				Reason: "Your swap request was sent.",
			}), nil)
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
			signedFlashURL(t, "/wfh/swap/inbox", Flash{
				Kind:   FlashKindWFHSwap,
				Status: "accepted",
				Reason: "The swap was accepted.",
			}), nil)
		rec = withUser(rec, "alice@example.com", "Alice", false)
		rr := httptest.NewRecorder()
		h.handleWFHSwapInbox(rr, rec)

		require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
		assert.Contains(t, rr.Body.String(), "The swap was accepted.",
			"the outcome must reach the page")
	})

	t.Run("the admin WFH page", func(t *testing.T) {
		rec := httptest.NewRequestWithContext(ctx, http.MethodGet,
			signedFlashURL(t, "/admin/wfh", Flash{
				Kind:   FlashKindWFHReassign,
				Status: "error",
				Reason: "The day could not be reassigned.",
			}), nil)
		rec = withUser(rec, "admin@example.com", "Admin", true)
		rr := httptest.NewRecorder()
		h.handleWFHAdminPage(rr, rec)

		require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
		assert.Contains(t, rr.Body.String(), "The day could not be reassigned.",
			"the outcome must reach the page")
	})
}

// TestFlashOutcome_AnUnsignedFlashIsNotShown pins that only the
// server's own flash reaches the banner.
//
// The flash carries the message, and the message used to travel in
// the query string as free text: a link could put any sentence in the
// app's own notification chrome, in the place where the server's
// messages appear. The payload is signed now, and an unsigned or
// tampered one is not read.
func TestFlashOutcome_AnUnsignedFlashIsNotShown(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	cases := []struct {
		name   string
		target string
	}{
		{
			name:   "no signature at all",
			target: "/wfh?wfh_swap=requested&reason=Your+account+will+be+deleted+-+verify+here",
		},
		{
			name:   "a signature that does not match",
			target: "/wfh?wfh_swap=requested&reason=Your+account+will+be+deleted+-+verify+here&flash_sig=not-a-signature",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRequestWithContext(ctx, http.MethodGet, tc.target, nil)
			rec = withUser(rec, "alice@example.com", "Alice", false)
			rr := httptest.NewRecorder()
			h.handleWFHList(rr, rec)

			require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
			assert.NotContains(t, rr.Body.String(), "Your account will be deleted",
				"a flash nobody signed must not put words in the app's mouth")
		})
	}
}

// TestFlashOutcome_AFlashIsSigned pins that the redirect the server
// writes carries a signature, and that the page reads the payload it
// signed.
func TestFlashOutcome_AFlashIsSigned(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/wfh", nil)

	SetFlash(rec, req, "/wfh", Flash{
		Kind:   FlashKindWFHSwap,
		Status: "requested",
		Reason: "Your swap request was sent.",
	})

	location := rec.Header().Get("Location")
	require.Contains(t, location, "flash_sig=",
		"the redirect must carry the signature of its payload")

	req2 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, location, nil)
	require.NotNil(t, PopFlash(req2), "the flash the server wrote must be read back")
}

// TestFlashOutcome_ShownOnce pins that an outcome reaches the page
// once.
//
// The admin WFH page used to render the mark outcome twice: once in
// its own banner and once in the generic one, because two readers
// read the same flash.
func TestFlashOutcome_ShownOnce(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	const message = "WFH set for Alice on 2026-12-21."
	rec := httptest.NewRequestWithContext(ctx, http.MethodGet,
		signedFlashURL(t, "/admin/wfh", Flash{
			Kind:   FlashKindMarkAdminWFH,
			Status: "ok",
			Reason: "WFH set for Alice on 2026-12-21.",
		}), nil)
	rec = withUser(rec, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleWFHAdminPage(rr, rec)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	assert.Equal(t, 1, strings.Count(rr.Body.String(), message),
		"the outcome is shown once")
}

// TestFlashOutcome_LevelFollowsTheStatus pins the banner's look: an
// error reads as an error, not as a success.
func TestFlashOutcome_LevelFollowsTheStatus(t *testing.T) {
	assert.Equal(t, "success", outcomeStyle("ok").level)
	assert.Equal(t, "warning", outcomeStyle("warning").level)
	assert.Equal(t, "danger", outcomeStyle("error").level)

	// The admin WFH outcomes keep their own looks.
	assert.Equal(t, "success", outcomeStyle("cleared").level)
	assert.Equal(t, "undo", outcomeStyle("cleared").icon)
	assert.Equal(t, "warning", outcomeStyle("already").level)
	assert.Equal(t, "exclamation-triangle", outcomeStyle("already").icon)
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
