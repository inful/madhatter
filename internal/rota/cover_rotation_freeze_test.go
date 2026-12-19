package rota

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/require"
)

// TestEngine_CoversOfALongLeaveSpreadAcrossTheTeam pins the fix for
// the frozen cover rotation.
//
// The cover rotation used to advance by the number of working days
// between two covers. With a team of N and covers N working days
// apart — which is what a long leave produces — that advance was N,
// which is N mod N: the rotation never moved and the same colleague
// covered every day of the absence.
//
// The rotation now advances one slot per cover, so the covers of a long
// leave spread across the team.
func TestEngine_CoversOfALongLeaveSpreadAcrossTheTeam(t *testing.T) {
	// Arrange — five members, one of them away for three weeks.
	ctx := context.Background()
	db, cleanup := setupTestDB(t)
	defer cleanup()

	aliceID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	for _, name := range []string{"Bob", "Carol", "Dave", "Erin"} {
		_, addErr := db.AddTeamMember(ctx, name, name+"@example.com", nil)
		require.NoError(t, addErr)
	}

	engine := NewEngine(db)
	from := time.Date(2024, 3, 4, 0, 0, 0, 0, time.UTC)
	to := time.Date(2024, 3, 22, 0, 0, 0, 0, time.UTC)
	require.NoError(t, engine.GenerateSchedule(ctx, from, to))

	leaveID, err := db.CreateLeaveRecord(ctx, aliceID,
		"2024-03-04", "2024-03-22", database.LeaveTypeLeave)
	require.NoError(t, err)
	require.NoError(t, engine.AssignCoversForLeave(ctx, leaveID))

	// Act — count who covered.
	coverers := map[string]struct{}{}
	covers := 0
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		assignments, err := db.GetAssignmentsByDate(ctx, d.Format("2006-01-02"))
		require.NoError(t, err)
		for _, a := range assignments {
			if !a.IsCover {
				continue
			}
			covers++
			coverers[a.MemberID] = struct{}{}
		}
	}

	// Assert — the covers went to more than one person.
	require.Greater(t, covers, 1, "the leave needs covers")
	require.Greater(t, len(coverers), 1,
		"the covers of a long leave must not all land on the same colleague")
}
