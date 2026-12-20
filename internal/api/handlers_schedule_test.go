package api

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGenerateSchedule_RefusesARangeLongerThanTheBound pins the
// range bound on the API surface.
//
// The engine writes one assignment per business day, so an unbounded
// range writes one row per day for the whole span — outside a
// transaction, against the single SQLite writer. The web form and the
// CLI refuse the same range; the API twin did not, so one request
// could ask for seventy thousand days of rota.
func TestGenerateSchedule_RefusesARangeLongerThanTheBound(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	_, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	input := &GenerateScheduleInput{}
	input.Body.StartDate = "2024-01-01"
	input.Body.EndDate = "2025-12-31"

	_, err = server.handleGenerateSchedule(ctx, input)
	require.Error(t, err)
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err),
		"a range longer than the bound must be refused")

	assignments, err := server.db.GetAssignmentsByDate(ctx, "2024-01-02")
	require.NoError(t, err)
	assert.Empty(t, assignments, "a refused range must not write an assignment")
}

// TestGenerateSchedule_RefusesARangeThatEndsBeforeItStarts pins the
// other half of the bound: a range that ends before it starts is
// refused too, exactly as the web form refuses it.
func TestGenerateSchedule_RefusesARangeThatEndsBeforeItStarts(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	_, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	input := &GenerateScheduleInput{}
	input.Body.StartDate = "2024-12-31"
	input.Body.EndDate = "2024-01-01"

	_, err = server.handleGenerateSchedule(ctx, input)
	require.Error(t, err)
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err),
		"a range that ends before it starts must be refused")
}

// TestGenerateSchedule_AcceptsARangeInsideTheBound pins that the
// bound does not refuse the ranges the app actually asks for: a year
// of rota is generated as before.
func TestGenerateSchedule_AcceptsARangeInsideTheBound(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	_, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	input := &GenerateScheduleInput{}
	input.Body.StartDate = "2024-01-01"
	input.Body.EndDate = "2024-06-30"

	resp, err := server.handleGenerateSchedule(ctx, input)
	require.NoError(t, err)
	assert.Equal(t, "Schedule generated successfully", resp.Body.Message)

	assignments, err := server.db.GetAssignmentsByDate(ctx, "2024-01-02")
	require.NoError(t, err)
	assert.NotEmpty(t, assignments, "a range inside the bound must be generated")
}
