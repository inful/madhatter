package api

import (
	"context"
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/inful/madhatter/internal/notify"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestListActiveAdmins_ReturnsTeamMemberIDs pins the recipient id
// contract for the "new user is waiting for approval" event.
//
// ResolveByID looks the recipient up in team_members, so the ref must
// carry the member id. users.id and team_members.id are unrelated
// UUIDs: returning the user id made every admin resolve to "member
// not found", and the notifier skipped them all.
func TestListActiveAdmins_ReturnsTeamMemberIDs(t *testing.T) {
	server, cleanup := setupTestServer(t)
	defer cleanup()

	ctx := context.Background()
	_, err := server.db.AddTeamMember(ctx, "Admin Person", "admin@example.com", nil)
	require.NoError(t, err)
	member, err := server.db.GetMemberByEmail(ctx, "admin@example.com")
	require.NoError(t, err)
	require.NotNil(t, member)

	_, err = server.db.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:      uuid.New().String(),
		Email:   "admin@example.com",
		Name:    "Admin Person",
		IsAdmin: sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)

	resolver := notify.NewDBResolver(server.db)
	refs, err := resolver.ListActiveAdmins(ctx)
	require.NoError(t, err)
	require.Len(t, refs, 1, "the admin must be listed")

	assert.Equal(t, member.ID, refs[0].ID, "the ref must carry the team-member id, not the user id")

	// And it must resolve, which is what the notifier does next.
	email, _, err := resolver.ResolveByID(ctx, refs[0].ID)
	require.NoError(t, err)
	assert.Equal(t, "admin@example.com", email)
}
