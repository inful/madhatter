package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTeamPage_DeleteConfirmationNamesWhatGoes pins that the delete
// confirmation says what the delete takes with it.
//
// Deleting a member is a hard delete: their duty days, their leave
// records, their WFH requests and their calendar subscription all go
// with them — the foreign keys cascade. The confirmation said only
// "all associated assignments", so the admin was told about the duty
// days and nothing about the rest.
func TestTeamPage_DeleteConfirmationNamesWhatGoes(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	_, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	rec := httptest.NewRequestWithContext(ctx, http.MethodGet, "/team", nil)
	rec = withUser(rec, "admin@example.com", "Admin", true)
	rr := httptest.NewRecorder()
	h.handleTeam(rr, rec)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	assert.Contains(t, body, "leave records",
		"the confirmation must say the leave records go too")
	assert.Contains(t, body, "WFH requests",
		"the confirmation must say the WFH requests go too")
	assert.Contains(t, body, "calendar subscription",
		"the confirmation must say the calendar subscription goes too")
	assert.Contains(t, body, "cannot be undone",
		"the confirmation must say the delete cannot be undone")
}
