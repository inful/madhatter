package auth

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/dates"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEnsureTeamMember_ProviderAddressChangeKeepsOneMember pins that
// the address on file is the identity.
//
// The identity provider's address may move on — a new mailbox, a
// corrected spelling. The account is found by (provider,
// provider_id), so the login still works; but the member row was
// looked up by the provider's new address, found nothing, and a
// SECOND member row was inserted: the rota carried two rows for one
// person, the headcount (and the on-site floor) was wrong, and the
// member's leave, WFH and notifications stayed on the old row.
//
// The account's address wins: the member row the account's address
// points at is kept.
func TestEnsureTeamMember_ProviderAddressChangeKeepsOneMember(t *testing.T) {
	db := setupTestDB(t)
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")

	userService := NewUserService(db.GetQueries())
	ctx := context.Background()

	// The first login: the account and the member row are created.
	first := &UserInfo{ID: "provider-1", Email: "alice@example.com", Name: "Alice"}
	account, err := userService.GetOrCreateUser(ctx, first, "forgejo")
	require.NoError(t, err)
	require.Equal(t, "alice@example.com", account.Email)
	require.NoError(t, userService.EnsureTeamMember(ctx, account, first, true))

	member, err := db.GetMemberByEmail(ctx, "alice@example.com")
	require.NoError(t, err)

	// The member has leave and WFH on file.
	start := time.Now().UTC().AddDate(0, 0, 7)
	_, err = db.CreateLeaveRecord(ctx, member.ID,
		start.Format("2006-01-02"), start.AddDate(0, 0, 2).Format("2006-01-02"),
		database.LeaveTypeLeave)
	require.NoError(t, err)

	// A WFH day is a working day: the data layer refuses a weekend.
	wfhDay := start.AddDate(0, 0, 3)
	for dates.IsWeekend(wfhDay) {
		wfhDay = wfhDay.AddDate(0, 0, 1)
	}
	_, err = db.CreateWFHRequest(ctx, member.ID, wfhDay.Format("2006-01-02"))
	require.NoError(t, err)

	// The member has muted the email notifications.
	require.NoError(t, db.SetNotificationEmailEnabled(ctx, member.ID, false, nil))

	// The provider's address moves on.
	moved := &UserInfo{ID: "provider-1", Email: "alice.new@example.com", Name: "Alice"}
	account2, err := userService.GetOrCreateUser(ctx, moved, "forgejo")
	require.NoError(t, err)
	require.Equal(t, "alice@example.com", account2.Email,
		"the account's address is the one on file")

	require.NoError(t, userService.EnsureTeamMember(ctx, account2, moved, true))

	// One person, one row on the rota.
	members, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	require.Len(t, members, 1, "the rota must not carry a second row for one person")
	assert.Equal(t, member.ID, members[0].ID)

	// The leave is still theirs.
	leaves, err := db.GetLeaveRecordsByMember(ctx, member.ID)
	require.NoError(t, err)
	assert.Len(t, leaves, 1, "the member keeps their leave")

	// The WFH request is still theirs.
	wfh, err := db.GetWFHRequestByMemberAndDate(ctx, member.ID, wfhDay.Format("2006-01-02"))
	require.NoError(t, err)
	assert.NotNil(t, wfh, "the member keeps their WFH")

	// The notification preference is still theirs.
	enabled, err := db.IsNotificationEmailEnabled(ctx, member.ID)
	require.NoError(t, err)
	assert.False(t, enabled, "the member keeps their notification preference")
}

// TestAdminAddressChangeKeepsTheLoginResolving pins the whole loop.
//
// The admin corrects the member's address; the identity provider
// still reports the old one. The member logs in again: the account
// moved with the member, so the login finds the account, the account
// points at the member, and the rota still carries one row for one
// person.
func TestAdminAddressChangeKeepsTheLoginResolving(t *testing.T) {
	db := setupTestDB(t)
	t.Setenv("TOKEN_ENCRYPTION_KEY", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")

	userService := NewUserService(db.GetQueries())
	ctx := context.Background()

	// The first login.
	first := &UserInfo{ID: "provider-1", Email: "alice@example.com", Name: "Alice"}
	account, err := userService.GetOrCreateUser(ctx, first, "forgejo")
	require.NoError(t, err)
	require.NoError(t, userService.EnsureTeamMember(ctx, account, first, true))

	member, err := db.GetMemberByEmail(ctx, "alice@example.com")
	require.NoError(t, err)

	// The admin corrects the member's address.
	require.NoError(t, db.UpdateTeamMember(ctx, member.ID, "Alice", "alice.new@example.com", nil))

	// The provider still reports the old address.
	again := &UserInfo{ID: "provider-1", Email: "alice@example.com", Name: "Alice"}
	account2, err := userService.GetOrCreateUser(ctx, again, "forgejo")
	require.NoError(t, err)
	require.Equal(t, "alice.new@example.com", account2.Email,
		"the account followed the member")

	require.NoError(t, userService.EnsureTeamMember(ctx, account2, again, true))

	// One row on the rota, and the session resolves to it.
	members, err := db.GetActiveTeamMembers(ctx)
	require.NoError(t, err)
	require.Len(t, members, 1, "the rota must not carry a second row for one person")
	assert.Equal(t, member.ID, members[0].ID)

	resolved, err := db.GetMemberByEmail(ctx, account2.Email)
	require.NoError(t, err, "the session must still resolve to a team member")
	assert.Equal(t, member.ID, resolved.ID)
}
