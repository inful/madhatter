package database

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAddTeamMember_RejectsControlCharacters pins the name check at
// the storage layer.
//
// The check used to live only in the two surfaces that write a name by
// hand — the web form and the API — so the other two write paths (the
// OAuth sign-up, which writes the display name the identity provider
// gives, and the CLI's team add) wrote names with a newline straight
// into the table. A name that carries a CRLF is a name that can forge
// an event in every calendar client's feed: the ICS SUMMARY is a line,
// and a newline inside the name ends it.
func TestAddTeamMember_RejectsControlCharacters(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	_, err := db.AddTeamMember(ctx, "Alice\r\nBcc: attacker@example.com", "alice@example.com", nil)
	require.Error(t, err, "a name with a newline must be refused")
	assert.Contains(t, err.Error(), "control character")

	_, err = db.AddTeamMember(ctx, "Bob\tSmith", "bob@example.com", nil)
	require.Error(t, err, "a name with a tab must be refused")

	// The ordinary names still go in.
	id, err := db.AddTeamMember(ctx, "Carol Smith", "carol@example.com", nil)
	require.NoError(t, err)
	assert.NotEmpty(t, id)
}

// TestUpdateTeamMember_RejectsControlCharacters is the same rule on
// the edit path.
func TestUpdateTeamMember_RejectsControlCharacters(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	id, err := db.AddTeamMember(ctx, "Carol Smith", "carol@example.com", nil)
	require.NoError(t, err)

	err = db.UpdateTeamMember(ctx, id, "Carol\nSmith", "carol@example.com", nil)
	require.Error(t, err, "a name with a newline must be refused")
	assert.Contains(t, err.Error(), "control character")

	// The row on disk is unchanged.
	member, err := db.GetMemberByID(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "Carol Smith", member.Name)
}
