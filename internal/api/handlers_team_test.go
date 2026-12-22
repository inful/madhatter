package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAddTeam_RejectsAControlCharacterInTheName pins that the API
// refuses the member names the web form refuses.
//
// The web path rejects control characters; the API path did not, and
// the name is concatenated into the ICS SUMMARY line — a CRLF in the
// name ends that line and forges an event in every subscriber's
// client.
func TestAddTeam_RejectsAControlCharacterInTheName(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	input := &AddTeamInput{}
	input.Body.Name = "Ali\r\nSUMMARY:forged"
	input.Body.Email = "ali@example.com"

	_, err := server.handleAddTeam(ctx, input)
	require.Error(t, err)
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err),
		"a name carrying a CRLF must be refused")

	members, err := server.db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	assert.Empty(t, members, "a refused member must not be stored")
}

// TestAddTeam_RejectsAControlCharacterInTheEmail is the same
// guarantee for the email field, which the web path also checks.
func TestAddTeam_RejectsAControlCharacterInTheEmail(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	input := &AddTeamInput{}
	input.Body.Name = "Alice"
	input.Body.Email = "ali\nce@example.com"

	_, err := server.handleAddTeam(ctx, input)
	require.Error(t, err)
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err))
}

// TestUpdateTeam_RejectsAControlCharacterInTheName pins the same
// guarantee on the update path: an admin who renames a member must
// not be able to smuggle a CRLF into the feed either.
func TestUpdateTeam_RejectsAControlCharacterInTheName(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	adminCtx := createTestContext(t, server)

	input := &UpdateTeamInput{ID: memberID}
	input.Body.Name = "Alice\r\nSUMMARY:forged"
	input.Body.Email = "alice@example.com"

	_, err = server.handleUpdateTeam(adminCtx, input)
	require.Error(t, err)
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err))

	member, err := server.db.GetMemberByID(ctx, memberID)
	require.NoError(t, err)
	assert.Equal(t, "Alice", member.Name, "the stored name must be unchanged")
}

// TestAddTeam_AcceptsANameWithInternationalCharacters pins that the
// check does not reject legitimate names: the control-character check
// is not a ban on non-ASCII.
func TestAddTeam_AcceptsANameWithInternationalCharacters(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	input := &AddTeamInput{}
	input.Body.Name = "Ava Müller"
	input.Body.Email = "ava@example.com"

	resp, err := server.handleAddTeam(ctx, input)
	require.NoError(t, err)
	assert.NotEmpty(t, resp.Body.ID)
}

// TestAddTeam_RejectsAnEmptyName pins that the API refuses the same
// member fields the web form refuses.
//
// The API had a looser copy of the web's validator: it checked only
// the control characters, so an empty name reached the database layer
// and came back as a 500.
func TestAddTeam_RejectsAnEmptyName(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	input := &AddTeamInput{}
	input.Body.Name = ""
	input.Body.Email = "alice@example.com"

	_, err := server.handleAddTeam(ctx, input)
	require.Error(t, err)
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err),
		"an empty name must be a 400")

	members, err := server.db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	assert.Empty(t, members, "a refused member must not be stored")
}

// TestAddTeam_RejectsAnInvalidEmail is the same guarantee for the
// email: the web form refuses an address that does not parse, and the
// API stored it.
func TestAddTeam_RejectsAnInvalidEmail(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	input := &AddTeamInput{}
	input.Body.Name = "Alice"
	input.Body.Email = "not-an-email"

	_, err := server.handleAddTeam(ctx, input)
	require.Error(t, err)
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err),
		"an unparseable email must be a 400")

	members, err := server.db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	assert.Empty(t, members, "a refused member must not be stored")
}

// TestUpdateTeam_RejectsAnInvalidEmail pins the same on the update
// path: a member's email is their identity, and a bad one must not be
// written over a good one.
func TestUpdateTeam_RejectsAnInvalidEmail(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	adminCtx := createTestContext(t, server)

	input := &UpdateTeamInput{ID: memberID}
	input.Body.Name = "Alice"
	input.Body.Email = "not-an-email"

	_, err = server.handleUpdateTeam(adminCtx, input)
	require.Error(t, err)
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err),
		"an unparseable email must be a 400")

	member, err := server.db.GetMemberByID(ctx, memberID)
	require.NoError(t, err)
	assert.Equal(t, "alice@example.com", member.Email,
		"the stored email must be unchanged")
}

// TestUpdateTeam_ForAMemberThatIsNotThereAnswers404 pins that a
// stale id is a 404.
//
// The update is an :exec query: zero rows affected is not an error,
// so a stale id was answered "updated successfully" while nothing
// changed.
func TestUpdateTeam_ForAMemberThatIsNotThereAnswers404(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)

	input := &UpdateTeamInput{ID: "00000000-0000-0000-0000-000000000000"}
	input.Body.Name = "Nobody"
	input.Body.Email = "nobody@example.com"

	_, err := server.handleUpdateTeam(ctx, input)
	require.Error(t, err)
	assert.Equal(t, http.StatusNotFound, statusOf(t, err),
		"a member that is not there must be a 404")
}

// TestDeleteTeam_ForAMemberThatIsNotThereAnswers404 pins the same for
// the delete, and that the rota is left alone: the delete runs
// HandleTeamChange, so a stale id rewrote the whole team's schedule
// for a no-op.
func TestDeleteTeam_ForAMemberThatIsNotThereAnswers404(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := createTestContext(t, server)
	_, err := server.db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	_, err = server.handleDeleteTeam(ctx, &DeleteTeamInput{ID: "00000000-0000-0000-0000-000000000000"})
	require.Error(t, err)
	assert.Equal(t, http.StatusNotFound, statusOf(t, err),
		"a member that is not there must be a 404")

	today := time.Now().UTC().Truncate(24 * time.Hour)
	assignments, err := server.db.GetAssignmentsByDateRange(ctx,
		today.Format("2006-01-02"),
		today.AddDate(0, 0, 14).Format("2006-01-02"))
	require.NoError(t, err)
	assert.Empty(t, assignments, "a stale id must not rewrite the team's schedule")
}
