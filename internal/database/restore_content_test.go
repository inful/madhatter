package database

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestValidateRestoreCandidate_RejectsABackupWithNoTeam pins that a
// backup of an empty database is refused.
//
// The schema check cannot see this: an empty file is migrated up to
// the live version and then matches it table for table, so the
// operator was told "Validation succeeded" for a 4096-byte file that
// held nothing — and the apply then emptied every table of the live
// rota, members included.
func TestValidateRestoreCandidate_RejectsABackupWithNoTeam(t *testing.T) {
	ctx := context.Background()
	live, cleanup := setupTestDB(t)
	defer cleanup()

	_, err := live.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// A backup of a database with the right schema and no members:
	// the file a backup command wrote when it ran in a folder that
	// held no database.
	empty := filepath.Join(t.TempDir(), "empty.db")
	emptyDB, err := New(empty)
	require.NoError(t, err)
	defer func() { _ = emptyDB.Close() }()

	backupBytes, err := emptyDB.CreateBackup(ctx)
	require.NoError(t, err)

	err = live.ValidateRestoreCandidate(ctx, backupBytes)
	require.Error(t, err, "a backup of an empty database must be refused")
	assert.Contains(t, err.Error(), "no team members")
}

// TestValidateRestoreCandidate_AcceptsABackupWithATeam pins that the
// new check refuses only the empty file.
func TestValidateRestoreCandidate_AcceptsABackupWithATeam(t *testing.T) {
	ctx := context.Background()
	live, cleanup := setupTestDB(t)
	defer cleanup()

	_, err := live.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	backupBytes, err := live.CreateBackup(ctx)
	require.NoError(t, err)

	assert.NoError(t, live.ValidateRestoreCandidate(ctx, backupBytes),
		"a backup of a real team must still be accepted")
}
