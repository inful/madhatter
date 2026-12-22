package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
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

// TestGenerateSchedule_FillsGapsWithoutMovingTheCoverRotation pins
// that the API fills the gaps in the rota, the way the web form does,
// and leaves the days that are already on the rota alone.
//
// The API ran a second rota engine over the whole range: it walked
// every day, including the days that already had an assignment,
// recomputed their cover and moved the cover rotation cursor for a
// day it then skipped on the unique constraint. The cursor ended up
// naming a colleague who was not covering anything, so the next cover
// was handed to the wrong person — the cover fairness drifted away
// from the rota on disk.
func TestGenerateSchedule_FillsGapsWithoutMovingTheCoverRotation(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	// Three members: one away, two who can cover.
	aliceID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	bobID, err := server.db.AddTeamMember(ctx, "Bob", "bob@example.com", nil)
	require.NoError(t, err)
	_, err = server.db.AddTeamMember(ctx, "Carol", "carol@example.com", nil)
	require.NoError(t, err)

	// Alice is away on the Monday.
	monday := time.Date(2024, time.March, 4, 0, 0, 0, 0, time.UTC)
	tuesday := monday.AddDate(0, 0, 1)
	_, err = server.db.CreateLeaveRecord(ctx, aliceID, monday.Format("2006-01-02"), monday.Format("2006-01-02"), database.LeaveTypeLeave)
	require.NoError(t, err)

	// The rota is filled through the server's one maintenance service.
	_, err = server.maintenance.GenerateMissingDays(ctx, monday, tuesday)
	require.NoError(t, err)

	beforeDate, beforeIndex, beforeMember, err := server.db.GetCoverRotationState(ctx)
	require.NoError(t, err)
	require.Equal(t, bobID, beforeMember, "Bob must be the one covering the Monday")

	input := &GenerateScheduleInput{}
	input.Body.StartDate = monday.Format("2006-01-02")
	input.Body.EndDate = tuesday.Format("2006-01-02")

	_, err = server.handleGenerateSchedule(ctx, input)
	require.NoError(t, err)

	afterDate, afterIndex, afterMember, err := server.db.GetCoverRotationState(ctx)
	require.NoError(t, err)
	assert.Equal(t, beforeDate, afterDate, "the cover rotation must not move")
	assert.Equal(t, beforeIndex, afterIndex, "the cover rotation must not move")
	assert.Equal(t, beforeMember, afterMember,
		"the cover rotation must still name the member who is covering the day on the rota")
}
