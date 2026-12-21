package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHandleLeaveImpact_RefusesAnUnboundedRange pins the bound on the
// guidance walk.
//
// The range arrives in a query string, so it is untrusted input:
// /leave/impact?start_date=0001-01-01&end_date=9999-12-31 is two and
// a half million business days, and the walk rebuilds the team's
// presence for every one of them -- 700 ms of CPU on one request, and
// a request anybody can make.
func TestHandleLeaveImpact_RefusesAnUnboundedRange(t *testing.T) {
	ctx := context.Background()
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	rec := httptest.NewRequestWithContext(ctx, http.MethodGet,
		"/leave/impact?member_id=x&start_date=0001-01-01&end_date=9999-12-31", nil)
	rec = withUser(rec, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()

	start := time.Now()
	h.handleLeaveImpact(rr, rec)
	elapsed := time.Since(start)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	assert.Less(t, elapsed, time.Second,
		"the unbounded range must be refused at once, not walked")
	assert.NotContains(t, rr.Body.String(), "below-floor",
		"no guidance is computed for an unbounded range")
}

// TestGuidanceRangeWithinBounds pins the window the guidance may walk:
// the history behind it and the planning horizon ahead of it.
func TestGuidanceRangeWithinBounds(t *testing.T) {
	db, cleanup := setupSwapTestDB(t)
	defer cleanup()

	h, err := NewHandler(db, &auth.AuthManager{}, &auth.Middleware{}, false, nil)
	require.NoError(t, err)

	now := time.Now().UTC()

	// The distant past and the distant future are refused.
	require.Error(t, h.guidanceRangeWithinBounds(now.AddDate(-100, 0, 0), now))
	require.Error(t, h.guidanceRangeWithinBounds(now, now.AddDate(100, 0, 0)))

	// A range around today is not.
	require.NoError(t, h.guidanceRangeWithinBounds(now.AddDate(0, 0, -1), now.AddDate(0, 0, 1)))
}
