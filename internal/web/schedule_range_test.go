package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHandleScheduleGenerate_RefusesAnUnboundedRange pins the size of
// the range the admin form may ask for.
//
// "Regenerate" deletes every assignment in the range and writes one
// per day. An unbounded range therefore deletes the whole rota and
// then tries to rebuild seventy thousand days of it — the request
// dies at the server's write timeout with the rota half rebuilt, and
// nothing says what happened.
func TestHandleScheduleGenerate_RefusesAnUnboundedRange(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	form := url.Values{}
	form.Set("start_date", "1900-01-01")
	form.Set("end_date", "2100-01-01")

	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/schedule/generate",
		strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "admin@example.com", "Admin", true)

	rr := httptest.NewRecorder()
	h.handleScheduleGenerate(rr, req)

	assert.Equal(t, http.StatusBadRequest, rr.Code,
		"an unbounded range must be refused, body=%s", rr.Body.String())

	// Nothing may have been deleted.
	rows, err := db.GetAssignmentsByDateRange(ctx, "1900-01-01", "2100-01-01")
	require.NoError(t, err)
	assert.Empty(t, rows, "the refused request must not have touched the rota")
}

// TestHandleScheduleGenerate_AcceptsAReasonableRange pins that the
// bound does not get in the way of the range the form offers.
func TestHandleScheduleGenerate_AcceptsAReasonableRange(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	form := url.Values{}
	form.Set("start_date", "2026-09-01")
	form.Set("end_date", "2026-09-30")

	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/schedule/generate",
		strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, "admin@example.com", "Admin", true)

	rr := httptest.NewRecorder()
	h.handleScheduleGenerate(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code, "body=%s", rr.Body.String())
	rows, err := db.GetAssignmentsByDateRange(ctx, "2026-09-01", "2026-09-30")
	require.NoError(t, err)
	assert.NotEmpty(t, rows, "the rota must have been filled")
}
