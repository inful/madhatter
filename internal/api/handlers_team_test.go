package api

import (
	"context"
	"net/http"
	"testing"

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
