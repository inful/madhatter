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
	_, err := db.CreateLeaveRecord(ctx, alice, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)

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

	// Alice's leave takes the day under the floor. The leave row is
	// committed first, exactly as the approval path does it — the
	// cohort reads the leave from the database.
	leave := database.LeaveRecord{
		MemberID:  alice,
		StartDate: mustParseDate(t, day),
		EndDate:   mustParseDate(t, day),
	}
	_, err := db.CreateLeaveRecord(ctx, alice, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)

	// Act
	withdrawn, err := svc.WithdrawWFHConflictingWithLeave(ctx, leave, actor, "Admin")
	require.NoError(t, err)

	// Assert — the day was brought back to the floor. With the leave
	// committed the day starts with nobody in the office, so both WFH
	// days have to go, the most recently settled one first.
	require.Len(t, withdrawn, 2)
	require.Equal(t, carol, withdrawn[0].MemberID,
		"the most recently settled WFH yields first")
	require.Equal(t, bob, withdrawn[1].MemberID)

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

func TestWithdrawWFHConflictingWithLeave_KeepsTheFloorWithAPermanentlyRemoteMember(t *testing.T) {
	// Arrange — one member never comes on site, one takes leave, one
	// has WFH, one is in the office. The on-site floor has to be kept
	// with the physical headcount, not with a count that treats the
	// permanently-remote member as someone who could be in the office.
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	actor := createActorUser(t, db)

	permanent := addWFHMember(t, db, "Permanent")
	alice := addWFHMember(t, db, "Alice")
	bob := addWFHMember(t, db, "Bob")
	carol := addWFHMember(t, db, "Carol")

	require.NoError(t, db.SetTeamMemberRecurringWFHDays(ctx, permanent, database.RecurringWFHDays{
		Monday: true, Tuesday: true, Wednesday: true, Thursday: true, Friday: true,
	}))

	day := leaveConflictDay(t)
	approvedWFH(t, db, bob, day)

	leave := database.LeaveRecord{
		MemberID:  alice,
		StartDate: mustParseDate(t, day),
		EndDate:   mustParseDate(t, day),
	}
	_, err := db.CreateLeaveRecord(ctx, alice, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)

	// Act
	withdrawn, err := svc.WithdrawWFHConflictingWithLeave(ctx, leave, actor, "Admin")
	require.NoError(t, err)

	// Assert — the on-site headcount ends up at or above the floor.
	cohort, err := svc.NewCohort(ctx, day)
	require.NoError(t, err)
	require.Len(t, withdrawn, 1, "the WFH day has to be freed")
	require.GreaterOrEqual(t, len(cohort.OnSite()), svc.MinOnsiteCount(cohort.PoolSize()),
		"the on-site headcount must hold the floor")
	_ = carol
}

func TestWithdrawWFHConflictingWithLeave_SkipsMembersWhoAreAlreadyAway(t *testing.T) {
	// Arrange — the most recently settled WFH belongs to someone who
	// is on leave that day. Freeing it would not bring anybody in, so
	// it is not the row to give up.
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	actor := createActorUser(t, db)

	alice := addWFHMember(t, db, "Alice")
	bob := addWFHMember(t, db, "Bob")
	carol := addWFHMember(t, db, "Carol")
	addWFHMember(t, db, "Dave")

	day := leaveConflictDay(t)

	// Bob is away that day and holds the newest WFH grant.
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, bob, day, time.Now().UTC().Add(time.Hour)))
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, carol, day, time.Now().UTC().Add(-time.Hour)))
	_, err := db.CreateLeaveRecord(ctx, alice, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)
	_, err = db.CreateLeaveRecord(ctx, bob, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)

	leave := database.LeaveRecord{
		MemberID:  alice,
		StartDate: mustParseDate(t, day),
		EndDate:   mustParseDate(t, day),
	}

	// Act
	withdrawn, err := svc.WithdrawWFHConflictingWithLeave(ctx, leave, actor, "Admin")
	require.NoError(t, err)

	// Assert — the row of the member who is already away is left alone.
	require.NotEmpty(t, withdrawn)
	for _, row := range withdrawn {
		require.NotEqual(t, bob, row.MemberID,
			"the WFH of a member who is already away does not free a seat")
	}
	require.Equal(t, carol, withdrawn[0].MemberID)
}

func TestWithdrawWFHConflictingWithLeave_LeavesAPermanentlyRemoteMemberAlone(t *testing.T) {
	// Arrange — a member who never comes on site holds a WFH day, and
	// the approved leave leaves the day short. Their day frees no
	// seat: they are not in the office to begin with, so withdrawing
	// it would change their working pattern for nothing.
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	actor := createActorUser(t, db)

	permanent := addWFHMember(t, db, "Permanent")
	alice := addWFHMember(t, db, "Alice")
	addWFHMember(t, db, "Bob")

	require.NoError(t, db.SetTeamMemberPermanentWFH(ctx, permanent, true))

	day := leaveConflictDay(t)
	approvedWFH(t, db, permanent, day)

	_, err := db.CreateLeaveRecord(ctx, alice, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)

	leave := database.LeaveRecord{
		MemberID:  alice,
		StartDate: mustParseDate(t, day),
		EndDate:   mustParseDate(t, day),
	}

	// Act
	withdrawn, err := svc.WithdrawWFHConflictingWithLeave(ctx, leave, actor, "Admin")
	require.NoError(t, err)

	// Assert — the permanently-remote member keeps their day.
	for _, row := range withdrawn {
		require.NotEqual(t, permanent, row.MemberID,
			"a member who never comes on site has no seat to free")
	}
	require.Equal(t, database.WFHStatusApproved,
		wfhStatusOn(t, db, permanent, day),
		"their WFH day must stay approved")
}

func TestWithdrawWFHConflictingWithLeave_KeepsTheLeaveesOwnDayWhenTheyNeverComeOnSite(t *testing.T) {
	// Arrange — the leavee never comes on site and holds a WFH day on
	// the day they take leave. The day does not change for them: they
	// are away either way, and their working pattern is not ours to
	// change.
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	actor := createActorUser(t, db)

	permanent := addWFHMember(t, db, "Permanent")
	addWFHMember(t, db, "Bob")

	require.NoError(t, db.SetTeamMemberPermanentWFH(ctx, permanent, true))

	day := leaveConflictDay(t)
	approvedWFH(t, db, permanent, day)

	_, err := db.CreateLeaveRecord(ctx, permanent, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)

	leave := database.LeaveRecord{
		MemberID:  permanent,
		StartDate: mustParseDate(t, day),
		EndDate:   mustParseDate(t, day),
	}

	// Act
	withdrawn, err := svc.WithdrawWFHConflictingWithLeave(ctx, leave, actor, "Admin")
	require.NoError(t, err)

	// Assert — their own day is left alone.
	require.Empty(t, withdrawn, "a member who never comes on site keeps their WFH day")
	require.Equal(t, database.WFHStatusApproved,
		wfhStatusOn(t, db, permanent, day),
		"their WFH day must stay approved")
}

// adminMarkedWFH creates an approved, admin-marked WFH row: the shape
// the admin override leaves on disk.
func adminMarkedWFH(t *testing.T, db *database.DB, memberID, date string, settledAt time.Time) {
	t.Helper()

	_, err := db.ExecContext(context.Background(),
		`INSERT INTO wfh_requests (id, member_id, date, status, is_admin_marked, origin, settled_at) VALUES (?, ?, ?, 'approved', 1, 'ad_hoc', ?)`,
		uuid.New().String(), memberID, date, settledAt)
	require.NoError(t, err)
}

func TestWithdrawWFHConflictingWithLeave_KeepsAdminMarkedRows(t *testing.T) {
	// Arrange — the leave approval drops the team below the on-site
	// floor, and the newest grant is a day an admin set. The floor must
	// not take it: a correction the system undoes on the next leave
	// approval is not a correction.
	ctx := context.Background()
	db, cleanup := setupWFHTestDB(t)
	defer cleanup()

	svc := NewService(db, testConfig())
	actor := createActorUser(t, db)

	alice := addWFHMember(t, db, "Alice")
	bob := addWFHMember(t, db, "Bob")
	carol := addWFHMember(t, db, "Carol")

	day := leaveConflictDay(t)

	// Bob's day was set by an admin and is the most recently settled
	// row, so it would be the one the floor frees first.
	adminMarkedWFH(t, db, bob, day, time.Now().UTC().Add(time.Hour))
	require.NoError(t, db.CreateApprovedRecurringWFHRequest(ctx, carol, day, time.Now().UTC().Add(-time.Hour)))

	_, err := db.CreateLeaveRecord(ctx, alice, day, day, database.LeaveTypeLeave)
	require.NoError(t, err)

	leave := database.LeaveRecord{
		MemberID:  alice,
		StartDate: mustParseDate(t, day),
		EndDate:   mustParseDate(t, day),
	}

	// Act
	withdrawn, err := svc.WithdrawWFHConflictingWithLeave(ctx, leave, actor, "Admin")
	require.NoError(t, err)

	// Assert — the other day is freed instead, and the admin's day
	// stays approved.
	require.Len(t, withdrawn, 1)
	require.Equal(t, carol, withdrawn[0].MemberID)
	require.Equal(t, database.WFHStatusApproved, wfhStatusOn(t, db, bob, day),
		"an admin-set day must survive the leave approval")
}

// wfhStatusOn is the status of the member's WFH row on the date.
func wfhStatusOn(t *testing.T, db *database.DB, memberID, date string) string {
	t.Helper()

	rows, err := db.GetWFHRequestsByMember(context.Background(), memberID)
	require.NoError(t, err)
	for i := range rows {
		if rows[i].Date == date {
			return rows[i].Status
		}
	}
	t.Fatalf("no WFH row for member %s on %s", memberID, date)
	return ""
}
