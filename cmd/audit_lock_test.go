package cmd

import (
	"context"
	"testing"
	"time"

	"github.com/inful/madhatter/internal/database"
	"github.com/inful/madhatter/internal/testutil"
	"github.com/inful/madhatter/internal/wfh"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRefuseUnderRunningServer pins that the write-capable commands
// refuse to run while a server holds the same database.
//
// Each of them builds its own rota engine — its own rotation cursor
// and its own lock — so the lock that serializes the cover passes
// inside one process cannot reach across two. Two passes over the
// same leave set at once mean the reconciler in each deletes the
// cover rows it judges stale before re-creating them: the day can
// transiently have no cover at all, and the cover the server emailed
// can be re-pointed at somebody else.
func TestRefuseUnderRunningServer(t *testing.T) {
	db := setupBackupTestDB(t)

	// The server holds the lock for its lifetime.
	lock, err := database.AcquireServerLock(db.Path())
	require.NoError(t, err)
	t.Cleanup(func() { _ = lock.Release() })

	for _, command := range []string{
		"reassign-covers",
		"schedule generate <start> <end>",
		"wfh purge",
		"swap reconcile",
	} {
		t.Run(command, func(t *testing.T) {
			err := refuseUnderRunningServer(db.Path(), command)
			require.Error(t, err,
				"%s writes the rota, so it must refuse under a running server", command)
			assert.Contains(t, err.Error(), "server is running")
		})
	}
}

// TestRefuseUnderRunningServer_AllowsReads pins that the read-only
// commands are unaffected: they only read, so a running server does
// not make them unsafe.
func TestRefuseUnderRunningServer_AllowsReads(t *testing.T) {
	db := setupBackupTestDB(t)

	lock, err := database.AcquireServerLock(db.Path())
	require.NoError(t, err)
	t.Cleanup(func() { _ = lock.Release() })

	for _, command := range []string{
		"team list",
		"leave list",
		"schedule view <date>",
		"calendar export <email> <output>",
		"migrate status",
	} {
		t.Run(command, func(t *testing.T) {
			assert.NoError(t, refuseUnderRunningServer(db.Path(), command),
				"%s only reads, so a running server does not make it unsafe", command)
		})
	}
}

// TestWFHPurgeRefusesAFutureCutoff pins the purge guard: the DELETE
// removes every WFH row dated before the cutoff, so a cutoff in the
// future would empty the table — today's approved days, the next
// window's pending requests, the admin-marked corrections, and the
// recurring rows the materializer will not re-create.
//
// The command is not reversible, so the guard is the only thing
// standing between a mistyped date and an empty table.
func TestWFHPurgeRefusesAFutureCutoff(t *testing.T) {
	db := setupBackupTestDB(t)
	ctx := context.Background()

	// A row dated today: the thing a future cutoff would delete.
	//
	// Today has to be a working day: the WFH service refuses a
	// weekend date, so a row dated Saturday or Sunday is never
	// created and the test fails for the calendar's reasons rather
	// than the purge's.
	memberID, err := db.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)
	today := testutil.NextBusinessDay(time.Now().UTC()).Format("2006-01-02")
	_, err = db.CreateWFHRequest(ctx, memberID, today)
	require.NoError(t, err)

	future := time.Now().UTC().AddDate(1, 0, 0).Format("2006-01-02")

	// The guard runs before the purge, so the row survives.
	svc := wfh.NewService(db, wfh.LoadConfigFromEnv())
	_, _, err = wfhPurgeWithOverride(ctx, db, svc, future, true)
	require.Error(t, err, "a future cutoff must stop the purge")
	assert.Contains(t, err.Error(), "must be before today")

	requests, err := db.GetWFHRequestsByMember(ctx, memberID)
	require.NoError(t, err)
	assert.Len(t, requests, 1,
		"a refused purge must leave today's WFH rows in place")
}
