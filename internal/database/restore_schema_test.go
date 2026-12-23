package database

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestValidateRestoreCandidate_RejectsABackupWithAnotherSchema pins
// that a backup whose schema differs is refused — the same version or
// not.
//
// The schema was compared only when the backup was OLDER than the
// live database, and only by table name. A backup of the same version
// with a different table set passed ("Validation succeeded"), and the
// copy then filled only the tables the backup carried: the tables it
// did not have kept their rows. Half a restored database, with no
// error.
func TestValidateRestoreCandidate_RejectsABackupWithAnotherSchema(t *testing.T) {
	ctx := context.Background()
	live, cleanup := setupTestDB(t)
	defer cleanup()

	_, err := live.AddTeamMember(ctx, "Alice", "alice@example.com", nil)
	require.NoError(t, err)

	// A backup of the same version whose schema differs: a table the
	// live database has, the backup does not.
	altered := filepath.Join(t.TempDir(), "altered.db")
	alteredDB, err := New(altered)
	require.NoError(t, err)
	defer func() { _ = alteredDB.Close() }()
	_, err = alteredDB.ExecContext(ctx, "DROP TABLE calendar_subscriptions")
	require.NoError(t, err)

	backupBytes, err := alteredDB.CreateBackup(ctx)
	require.NoError(t, err)

	err = live.ValidateRestoreCandidate(ctx, backupBytes)
	assert.Error(t, err, "a backup with another schema must be refused")
}

// TestValidateRestoreCandidate_RejectsABackupWithAnotherColumnShape
// pins that the columns are compared too.
//
// The copy writes "INSERT INTO table SELECT *", so a table with a
// different shape passed the table-name check and failed at the copy —
// after the operator was told the validation succeeded.
func TestValidateRestoreCandidate_RejectsABackupWithAnotherColumnShape(t *testing.T) {
	ctx := context.Background()
	live, cleanup := setupTestDB(t)
	defer cleanup()

	altered := filepath.Join(t.TempDir(), "altered.db")
	alteredDB, err := New(altered)
	require.NoError(t, err)
	defer func() { _ = alteredDB.Close() }()

	// A column the live database has, the backup does not.
	_, err = alteredDB.ExecContext(ctx, "ALTER TABLE team_members DROP COLUMN birthdate")
	require.NoError(t, err)

	backupBytes, err := alteredDB.CreateBackup(ctx)
	require.NoError(t, err)

	err = live.ValidateRestoreCandidate(ctx, backupBytes)
	assert.Error(t, err, "a backup with another column shape must be refused")
}
