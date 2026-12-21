package database

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/inful/madhatter/internal/database/sqlc"
	"github.com/stretchr/testify/require"
)

func TestCreateLeaveProposal_DefaultsToProposed(t *testing.T) {
	// Arrange
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	start := time.Now().UTC().AddDate(0, 1, 0).Format("2006-01-02")
	end := time.Now().UTC().AddDate(0, 1, 3).Format("2006-01-02")

	// Act
	id, err := db.CreateLeaveProposal(ctx, LeaveProposal{
		MemberID:  memberID,
		StartDate: start,
		EndDate:   end,
	})

	// Assert
	require.NoError(t, err)
	require.NotEmpty(t, id)

	got, err := db.GetLeaveProposal(ctx, id)
	require.NoError(t, err)
	require.Equal(t, LeaveProposalStatusProposed, got.Status)
	require.Equal(t, memberID, got.MemberID)
	require.Equal(t, start, got.StartDate)
	require.Equal(t, end, got.EndDate)
	require.Empty(t, got.DecidedBy)
	require.Empty(t, got.DecidedAt)
	require.NotEmpty(t, got.CreatedAt)
}

// TestCountLeaveProposalsByStatus pins the count the menu badge
// shows: the number of proposals in one status, and nothing else.
// The badge must not need the rows themselves.
func TestCountLeaveProposalsByStatus(t *testing.T) {
	// Arrange
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	for range 3 {
		_, err = db.CreateLeaveProposal(ctx, LeaveProposal{
			MemberID:  memberID,
			StartDate: "2026-01-05",
			EndDate:   "2026-01-06",
		})
		require.NoError(t, err)
	}
	_, err = db.CreateLeaveProposal(ctx, LeaveProposal{
		MemberID:  memberID,
		StartDate: "2026-01-07",
		EndDate:   "2026-01-08",
		Status:    LeaveProposalStatusApproved,
	})
	require.NoError(t, err)

	// Act
	proposed, err := db.CountLeaveProposalsByStatus(ctx, LeaveProposalStatusProposed)
	require.NoError(t, err)
	approved, err := db.CountLeaveProposalsByStatus(ctx, LeaveProposalStatusApproved)
	require.NoError(t, err)
	denied, err := db.CountLeaveProposalsByStatus(ctx, LeaveProposalStatusDenied)
	require.NoError(t, err)

	// Assert
	require.Equal(t, int64(3), proposed)
	require.Equal(t, int64(1), approved)
	require.Equal(t, int64(0), denied)
}

func TestTransitionLeaveProposal_RejectsWrongFromStatus(t *testing.T) {
	// Arrange
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	id, err := db.CreateLeaveProposal(ctx, LeaveProposal{
		MemberID:  memberID,
		StartDate: "2026-12-21",
		EndDate:   "2026-12-23",
	})
	require.NoError(t, err)

	// Act — the row is 'proposed', so a transition that claims it is
	// 'denied' must not match.
	err = db.TransitionLeaveProposal(ctx, id, LeaveProposalStatusDenied, LeaveProposalStatusApproved, "admin-1", "")

	// Assert
	require.Error(t, err)
	require.ErrorIs(t, err, ErrLeaveProposalStateConflict)

	got, err := db.GetLeaveProposal(ctx, id)
	require.NoError(t, err)
	require.Equal(t, LeaveProposalStatusProposed, got.Status)
}

func TestTransitionLeaveProposal_SetsDecisionFields(t *testing.T) {
	// Arrange
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	adminID := createTestUser(t, db, "admin@example.com", true)

	id, err := db.CreateLeaveProposal(ctx, LeaveProposal{
		MemberID:  memberID,
		StartDate: "2026-12-21",
		EndDate:   "2026-12-23",
	})
	require.NoError(t, err)

	// Act
	err = db.TransitionLeaveProposal(ctx, id, LeaveProposalStatusProposed, LeaveProposalStatusApproved, adminID, "")

	// Assert
	require.NoError(t, err)

	got, err := db.GetLeaveProposal(ctx, id)
	require.NoError(t, err)
	require.Equal(t, LeaveProposalStatusApproved, got.Status)
	require.Equal(t, adminID, got.DecidedBy)
	require.NotEmpty(t, got.DecidedAt)
}

func TestHasOverlappingLeaveProposal(t *testing.T) {
	// Arrange
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// Act — a second proposal overlapping the first.
	_, err = db.CreateLeaveProposal(ctx, LeaveProposal{
		MemberID:  memberID,
		StartDate: "2026-12-23",
		EndDate:   "2026-12-28",
	})
	require.NoError(t, err)

	overlaps, err := db.HasOverlappingLeaveProposal(ctx, memberID, "2026-12-21", "2026-12-23")
	require.NoError(t, err)
	require.True(t, overlaps, "a proposal starting on the other proposal's last day overlaps")

	// Assert — a range that starts the day after the other one ends
	// shares no day with it, so it does not overlap.
	overlaps, err = db.HasOverlappingLeaveProposal(ctx, memberID, "2026-12-29", "2026-12-30")
	require.NoError(t, err)
	require.False(t, overlaps, "abutting ranges do not overlap")

	// A range that ends on the other proposal's last day shares that
	// day, so it does overlap.
	overlaps, err = db.HasOverlappingLeaveProposal(ctx, memberID, "2026-12-26", "2026-12-28")
	require.NoError(t, err)
	require.True(t, overlaps, "a proposal ending on the other proposal's last day overlaps")
}

func TestApproveLeaveProposal_CreatesLeaveAndMarksApproved(t *testing.T) {
	// Arrange
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	adminID := createTestUser(t, db, "admin@example.com", true)

	proposalID, err := db.CreateLeaveProposal(ctx, LeaveProposal{
		MemberID:  memberID,
		StartDate: "2026-12-21",
		EndDate:   "2026-12-23",
	})
	require.NoError(t, err)

	// Act
	leaveID, err := db.ApproveLeaveProposal(ctx, proposalID, adminID)

	// Assert
	require.NoError(t, err)
	require.NotEmpty(t, leaveID)

	leave, err := db.GetLeaveByID(ctx, leaveID)
	require.NoError(t, err)
	require.Equal(t, memberID, leave.MemberID)
	require.Equal(t, "2026-12-21", leave.StartDate.Format("2006-01-02"))
	require.Equal(t, "2026-12-23", leave.EndDate.Format("2006-01-02"))
	require.Equal(t, "pending", leave.Status)

	got, err := db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	require.Equal(t, LeaveProposalStatusApproved, got.Status)
	require.Equal(t, adminID, got.DecidedBy)
}

func TestApproveLeaveProposal_RollsBackWhenTheDecisionFails(t *testing.T) {
	// Arrange
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	proposalID, err := db.CreateLeaveProposal(ctx, LeaveProposal{
		MemberID:  memberID,
		StartDate: "2026-12-21",
		EndDate:   "2026-12-23",
	})
	require.NoError(t, err)

	// Act — the decision references a user that does not exist, so the
	// update fails after the leave row has been written.
	leaveID, err := db.ApproveLeaveProposal(ctx, proposalID, "no-such-admin")

	// Assert — the leave insert must not survive the failed approval.
	require.Error(t, err)
	require.Empty(t, leaveID)

	leaves, err := db.GetLeaveRecords(ctx)
	require.NoError(t, err)
	require.Empty(t, leaves, "the rolled-back leave row must not be persisted")

	got, err := db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	require.Equal(t, LeaveProposalStatusProposed, got.Status)
}

func TestApproveLeaveProposal_RejectsOverlappingLeave(t *testing.T) {
	// Arrange
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	adminID := createTestUser(t, db, "admin@example.com", true)

	_, err = db.CreateLeaveRecord(ctx, memberID, "2026-12-22", "2026-12-24", LeaveTypeLeave)
	require.NoError(t, err)

	proposalID, err := db.CreateLeaveProposal(ctx, LeaveProposal{
		MemberID:  memberID,
		StartDate: "2026-12-21",
		EndDate:   "2026-12-23",
	})
	require.NoError(t, err)

	// Act
	leaveID, err := db.ApproveLeaveProposal(ctx, proposalID, adminID)

	// Assert
	require.Error(t, err)
	require.ErrorIs(t, err, ErrLeaveOverlap)
	require.Empty(t, leaveID)

	got, err := db.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	require.Equal(t, LeaveProposalStatusProposed, got.Status)
}

// createTestUser inserts an active user and returns its id. The
// decided_by column is a foreign key, so a decision needs a real user.
func createTestUser(t *testing.T, db *DB, email string, admin bool) string {
	t.Helper()

	isAdmin := sql.NullInt64{}
	if admin {
		isAdmin = sql.NullInt64{Int64: 1, Valid: true}
	}

	user, err := db.queries.CreateActiveUser(context.Background(), sqlc.CreateActiveUserParams{
		ID:         uuid.New().String(),
		Email:      email,
		Name:       email,
		Provider:   "test",
		ProviderID: email,
		IsAdmin:    isAdmin,
	})
	require.NoError(t, err)
	return user.ID
}

func TestLeaveProposalMigration_AppliesAndRollsBack(t *testing.T) {
	// Arrange — the test database is migrated on creation, so the
	// proposal table and the traceability column must already be there.
	db, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	var tableName string
	err := db.db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='leave_proposals'").Scan(&tableName)
	require.NoError(t, err)
	require.Equal(t, "leave_proposals", tableName)
	require.True(t, leaveRecordsHasColumn(t, db, "source_proposal_id"), "leave_records.source_proposal_id should exist")
	require.False(t, leaveProposalsHasColumn(t, db, "note"), "the note column was dropped")

	// Act — roll back to the version before the table existed. The
	// note column was dropped in the migration after it, so one step
	// back is not enough.
	require.NoError(t, MigrateToVersion(db.db, 31))

	// Assert — the table and the column are both gone.
	err = db.db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='leave_proposals'").Scan(&tableName)
	require.Error(t, err, "leave_proposals should not exist after the rollback")
	require.False(t, leaveRecordsHasColumn(t, db, "source_proposal_id"), "leave_records.source_proposal_id should be gone")
}

// leaveRecordsHasColumn reports whether leave_records has the given
// column.
func leaveRecordsHasColumn(t *testing.T, db *DB, column string) bool {
	t.Helper()

	rows, err := db.db.QueryContext(context.Background(), "PRAGMA table_info(leave_records)")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			cid        int
			name       string
			colType    string
			notNull    int
			defaultV   any
			primaryKey int
		)
		require.NoError(t, rows.Scan(&cid, &name, &colType, &notNull, &defaultV, &primaryKey))
		if name == column {
			return true
		}
	}
	require.NoError(t, rows.Err())
	return false
}

// TestApproveLeaveProposal_ConcurrentApprovalsLeaveOneLeave covers two
// admins deciding the same request at the same moment.
//
// Exactly one of them may win: the transaction's conditional update is
// the gate, and SQLite gives the other one a lock error. Either way
// there is one leave row and one approved request — the loser must
// not leave a second leave behind, and must not find the request
// still pending.
func TestApproveLeaveProposal_ConcurrentApprovalsLeaveOneLeave(t *testing.T) {
	// Arrange — two connections to the same file, so both admins are
	// really writing.
	path := filepath.Join(t.TempDir(), "concurrent.db")
	db1, err := New(path)
	require.NoError(t, err)
	defer func() { _ = db1.Close() }()
	db2, err := New(path)
	require.NoError(t, err)
	defer func() { _ = db2.Close() }()

	ctx := context.Background()
	memberID, err := db1.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	user, err := db1.GetQueries().CreateActiveUser(ctx, sqlc.CreateActiveUserParams{
		ID:         uuid.New().String(),
		Email:      "admin@example.com",
		Name:       "Admin",
		Provider:   "test",
		ProviderID: "admin@example.com",
		IsAdmin:    sql.NullInt64{Int64: 1, Valid: true},
	})
	require.NoError(t, err)

	proposalID, err := db1.CreateLeaveProposal(ctx, LeaveProposal{
		MemberID:  memberID,
		StartDate: "2027-05-03",
		EndDate:   "2027-05-07",
	})
	require.NoError(t, err)

	// Act
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			db := db1
			if i == 1 {
				db = db2
			}
			_, approveErr := db.ApproveLeaveProposal(ctx, proposalID, user.ID)
			errs[i] = approveErr
		}(i)
	}
	wg.Wait()

	// Assert — one approval, one leave, and the request is decided.
	successes := 0
	for _, err := range errs {
		if err == nil {
			successes++
		}
	}
	require.Equal(t, 1, successes, "exactly one admin may approve the request (errors: %v, %v)", errs[0], errs[1])

	leaves, err := db1.GetLeaveRecords(ctx)
	require.NoError(t, err)
	require.Len(t, leaves, 1, "the request must not become two leaves")

	proposal, err := db1.GetLeaveProposal(ctx, proposalID)
	require.NoError(t, err)
	require.Equal(t, LeaveProposalStatusApproved, proposal.Status)
}

// leaveProposalsHasColumn reports whether leave_proposals has the
// given column.
func leaveProposalsHasColumn(t *testing.T, db *DB, column string) bool {
	t.Helper()

	rows, err := db.db.QueryContext(context.Background(), "PRAGMA table_info(leave_proposals)")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			cid        int
			name       string
			colType    string
			notNull    int
			defaultVal any
			primaryKey int
		)
		require.NoError(t, rows.Scan(&cid, &name, &colType, &notNull, &defaultVal, &primaryKey))
		if name == column {
			return true
		}
	}
	require.NoError(t, rows.Err())
	return false
}
