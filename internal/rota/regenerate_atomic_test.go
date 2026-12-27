package rota

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRegenerateSchedule_AFailureLeavesTheRotaAlone pins that a
// regeneration that fails part-way changes nothing.
//
// The delete and the rebuild ran as separate statements, each its own
// write. A failure in the middle — the request dies at the server's
// write timeout, the database is busy, a member is deleted while the
// pass runs — left the range half rebuilt: the days before the
// failure carried new rows and the days after it carried nothing at
// all, so nobody was on duty for them.
//
// The whole run is one transaction now: it lands or it does not.
func TestRegenerateSchedule_AFailureLeavesTheRotaAlone(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	seedTeam(t, ctx, db, []string{"Alice", "Bob", "Carol"})
	engine := NewEngine(db)
	maintenance := NewScheduleMaintenance(db)

	start := time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC) // Mon
	end := time.Date(2024, 1, 19, 0, 0, 0, 0, time.UTC)   // Fri
	require.NoError(t, engine.GenerateSchedule(ctx, start, end))

	before := assignmentIDsByDate(t, ctx, db, start, end)
	require.Len(t, before, 5, "every working day of the range has an assignment")

	// The third day of the range refuses the write.
	_, err := db.ExecContext(ctx, `
		CREATE TRIGGER fail_midway BEFORE INSERT ON rota_assignments
		WHEN date(NEW.date) = '2024-01-17'
		BEGIN
			SELECT RAISE(ABORT, 'the write failed');
		END`)
	require.NoError(t, err)

	_, err = maintenance.RegenerateSchedule(ctx, start, end)
	require.Error(t, err, "the regeneration must report the failure")

	after := assignmentIDsByDate(t, ctx, db, start, end)
	assert.Equal(t, before, after,
		"a failed regeneration must leave the rota exactly as it was")
}

// assignmentIDsByDate returns the assignment ids of every working day
// in [start, end], keyed by date.
func assignmentIDsByDate(t *testing.T, ctx context.Context, db *database.DB, start, end time.Time) map[string]string {
	t.Helper()
	out := make(map[string]string)
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		if isWeekend(d) {
			continue
		}
		dateStr := d.Format("2006-01-02")
		assignments, err := db.GetAssignmentsByDate(ctx, dateStr)
		require.NoError(t, err)
		require.NotEmpty(t, assignments, "%s has an assignment", dateStr)
		out[dateStr] = assignments[0].ID
	}
	return out
}
