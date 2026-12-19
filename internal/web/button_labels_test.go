package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLeaveManagement_WithdrawNamesItsRequest checks that the
// withdraw button says which request it withdraws. The page carries a
// row of them, so a bare "Withdraw" leaves the reader guessing which
// request a click would take back.
func TestLeaveManagement_WithdrawNamesItsRequest(t *testing.T) {
	ctx := context.Background()
	db, h, cleanup := setupLeaveTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	_, err = db.CreateLeaveProposal(ctx, database.LeaveProposal{
		MemberID:  aliceID,
		StartDate: "2026-09-01",
		EndDate:   "2026-09-03",
		LeaveType: database.LeaveTypeLeave,
		Status:    database.LeaveProposalStatusProposed,
	})
	require.NoError(t, err)

	rec := httptest.NewRequestWithContext(ctx, http.MethodGet, "/leave/manage", nil)
	rec = withUser(rec, "alice@example.com", "Alice", false)
	rr := httptest.NewRecorder()
	h.handleLeaveManagement(rr, rec)

	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	body := rr.Body.String()
	assert.Contains(t, body, `aria-label="Withdraw leave for Alice, 2026-09-01 to 2026-09-03"`,
		"the button must name the request it withdraws")
	assert.Contains(t, body, `data-confirm="Withdraw Alice's leave from 2026-09-01 to 2026-09-03?"`,
		"the confirmation must name the request, so a click on the wrong row is caught")
	assert.Contains(t, body, "Withdraw leave",
		"the visible label must say what is withdrawn")
}

// TestTeamPage_ButtonsNameTheirMember checks that the admin buttons
// on the team page say whose they are. Every member row carries the
// same buttons, so "Save" on its own says nothing.
func TestTeamPage_ButtonsNameTheirMember(t *testing.T) {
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
	assert.Contains(t, body, `aria-label="Save recurring WFH days for Alice"`,
		"the recurring-WFH button must say whose days it saves")
	assert.Contains(t, body, `aria-label="Save exemption from seat-cap picker for Alice"`,
		"the exemption button must say whose exemption it saves")
	assert.Contains(t, body, `aria-label="Edit Alice"`,
		"the edit button must say whose it edits")
	assert.Contains(t, body, `aria-label="Delete Alice"`,
		"the delete button must say whose it deletes")
	assert.NotContains(t, body, ">Save<",
		"a bare Save button says nothing about what it saves")
}
