package wfh

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/require"
)

// leaveConflictDay is a weekday a couple of days out, so the leave is
// in the future and the withdrawal is allowed.
func leaveConflictDay(t *testing.T) string {
	t.Helper()

	day := time.Now().UTC().AddDate(0, 0, 2)
	for day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
		day = day.AddDate(0, 0, 1)
	}
	return day.Format("2006-01-02")
}

// addWFHMember adds an active team member and returns its id.
func addWFHMember(t *testing.T, db *database.DB, name string) string {
	t.Helper()

	id, err := db.AddTeamMember(context.Background(), name, name+"@example.com", nil)
	require.NoError(t, err)
	return id
}

// approvedWFH creates an approved WFH row for the member on the date.
func approvedWFH(t *testing.T, db *database.DB, memberID, date string) {
	t.Helper()

	require.NoError(t, db.CreateApprovedRecurringWFHRequest(context.Background(), memberID, date, time.Now().UTC()))
}

// approvedWFHOnAnyDate creates an approved WFH row even for a date in
// the past, which the recurring helper refuses.
func approvedWFHOnAnyDate(t *testing.T, db *database.DB, memberID, date string) {
	t.Helper()

	day, err := time.Parse("2006-01-02", date)
	require.NoError(t, err)
	_, err = db.GetQueries().CreateApprovedRecurringWFHRequest(context.Background(), sqlc.CreateApprovedRecurringWFHRequestParams{
		ID:        uuid.New().String(),
		MemberID:  memberID,
		Date:      day,
		SettledAt: sql.NullTime{Time: time.Now().UTC(), Valid: true},
	})
	require.NoError(t, err)
}

// createActorUser creates a user the withdrawal can record as its
// actor — withdrawn_by is a foreign key to users.
func createActorUser(t *testing.T, db *database.DB) string {
	t.Helper()

	user, err := db.GetQueries().CreateActiveUser(context.Background(), sqlc.CreateActiveUserParams{
		ID:         uuid.New().String(),
		Email:      "admin@example.com",
		Name:       "Admin",
		Provider:   "test",
		ProviderID: "admin@example.com",
		IsAdmin:    sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)
	return user.ID
}

func TestWithdrawWFHConflictingWithLeave_WithdrawsLeaveesOwnWFH(t *testing.T) {
	// Arrange — the person taking leave also had WFH approved for
	// the same day.
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	actor := createActorUser(t, db)

	alice := addWFHMember(t, db, "Alice")
	day := leaveConflictDay(t)
	approvedWFH(t, db, alice, day)

	leave := database.LeaveRecord{
		MemberID:  alice,
		StartDate: mustParseDate(t, day),
		EndDate:   mustParseDate(t, day),
	}

	// Act
	withdrawn, err := svc.WithdrawWFHConflictingWithLeave(ctx, leave, actor, "Admin")
	require.NoError(t, err)
	require.Len(t, withdrawn, 1)

	// Assert
	row, err := db.GetWFHRequestByID(ctx, withdrawn[0].ID)
	require.NoError(t, err)
	require.Equal(t, database.WFHStatusWithdrawn, row.Status)
}

func TestWithdrawWFHConflictingWithLeave_WithdrawsOthersWFHLIFOUntilFloorHolds(t *testing.T) {
	// Arrange — three members, one on WFH and one on leave, so the
	// floor is two and a third absence breaks it.
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	actor := createActorUser(t, db)

	alice := addWFHMember(t, db, "Alice")
	bob := addWFHMember(t, db, "Bob")
	carol := addWFHMember(t, db, "Carol")

	day := leaveConflictDay(t)

	// Bob's WFH was settled first, Carol's later. The most recent
	// grant yields first.
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, bob, day, time.Now().UTC().Add(-time.Hour)))
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, carol, day, time.Now().UTC().Add(time.Hour)))

	// Alice's leave takes the day to one on site, below the floor.
	leave := database.LeaveRecord{
		MemberID:  alice,
		StartDate: mustParseDate(t, day),
		EndDate:   mustParseDate(t, day),
	}

	// Act
	withdrawn, err := svc.WithdrawWFHConflictingWithLeave(ctx, leave, actor, "Admin")
	require.NoError(t, err)

	// Assert — one WFH day was freed.
	require.Len(t, withdrawn, 1)
	require.Equal(t, carol, withdrawn[0].MemberID,
		"the most recently settled WFH yields first")

	row, err := db.GetWFHRequestByID(ctx, withdrawn[0].ID)
	require.NoError(t, err)
	require.Equal(t, database.WFHStatusWithdrawn, row.Status)
}

func TestWithdrawWFHConflictingWithLeave_LeavesDayShortWhenNothingToWithdraw(t *testing.T) {
	// Arrange — nobody has WFH on the day, so there is nothing to free.
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	actor := createActorUser(t, db)

	alice := addWFHMember(t, db, "Alice")
	day := leaveConflictDay(t)

	leave := database.LeaveRecord{
		MemberID:  alice,
		StartDate: mustParseDate(t, day),
		EndDate:   mustParseDate(t, day),
	}

	// Act
	withdrawn, err := svc.WithdrawWFHConflictingWithLeave(ctx, leave, actor, "Admin")

	// Assert
	require.NoError(t, err)
	require.Empty(t, withdrawn)
}

func TestWithdrawWFHConflictingWithLeave_SkipsPastDates(t *testing.T) {
	// Arrange — a leave that already happened.
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	actor := createActorUser(t, db)

	alice := addWFHMember(t, db, "Alice")
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	approvedWFHOnAnyDate(t, db, alice, yesterday)

	leave := database.LeaveRecord{
		MemberID:  alice,
		StartDate: mustParseDate(t, yesterday),
		EndDate:   mustParseDate(t, yesterday),
	}

	// Act
	withdrawn, err := svc.WithdrawWFHConflictingWithLeave(ctx, leave, actor, "Admin")

	// Assert — a day that has passed is left alone.
	require.NoError(t, err)
	require.Empty(t, withdrawn)

	row, err := db.GetWFHRequestByID(ctx, mustWFHRequestID(t, db, alice, yesterday))
	require.NoError(t, err)
	require.Equal(t, database.WFHStatusApproved, row.Status)
}

func TestWithdrawWFHConflictingWithLeave_NotifiesTheAffectedMember(t *testing.T) {
	// Arrange
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	actor := createActorUser(t, db)
	recorder := &recordingNotifier{}
	svc.SetNotifier(recorder)

	alice := addWFHMember(t, db, "Alice")
	day := leaveConflictDay(t)
	approvedWFH(t, db, alice, day)

	leave := database.LeaveRecord{
		MemberID:  alice,
		StartDate: mustParseDate(t, day),
		EndDate:   mustParseDate(t, day),
	}

	// Act
	_, err := svc.WithdrawWFHConflictingWithLeave(ctx, leave, actor, "Admin")
	require.NoError(t, err)

	// Assert — the member is told their WFH day is gone.
	require.Len(t, recorder.events, 1)
	require.Equal(t, alice, recorder.events[0].MemberID)
	require.Equal(t, database.WFHStatusWithdrawn, recorder.events[0].NewStatus)
}

// mustParseDate parses a "2006-01-02" string for the tests.
func mustParseDate(t *testing.T, date string) time.Time {
	t.Helper()

	parsed, err := time.Parse("2006-01-02", date)
	require.NoError(t, err)
	return parsed
}

// mustWFHRequestID returns the id of the member's WFH row on the date.
func mustWFHRequestID(t *testing.T, db *database.DB, memberID, date string) string {
	t.Helper()

	rows, err := db.GetWFHRequestsByMember(context.Background(), memberID)
	require.NoError(t, err)
	for i := range rows {
		if rows[i].Date == date {
			return rows[i].ID
		}
	}
	t.Fatalf("no WFH row for member %s on %s", memberID, date)
	return ""
}
