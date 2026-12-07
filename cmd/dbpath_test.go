package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDbPath pins the DATABASE_PATH contract. The variable is set in
// the OKE deployment; when nothing read it, the app silently used the
// process working directory instead, so changing either one opened a
// second, empty database.
func TestDbPath(t *testing.T) {
	t.Run("falls back to the historical default", func(t *testing.T) {
		t.Setenv("DATABASE_PATH", "")
		got, err := dbPath()
		require.NoError(t, err)
		assert.Equal(t, supportRotaDBPath, got)
	})

	t.Run("honors DATABASE_PATH", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "live.db")
		require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))
		t.Setenv("DATABASE_PATH", file)

		got, err := dbPath()
		require.NoError(t, err)
		assert.Equal(t, file, got)
	})

	t.Run("ignores a whitespace-only value", func(t *testing.T) {
		t.Setenv("DATABASE_PATH", "   ")
		got, err := dbPath()
		require.NoError(t, err)
		assert.Equal(t, supportRotaDBPath, got)
	})

	// The guard that would have turned the v0.40.0 outage into a
	// startup error: a DATABASE_PATH naming a file that does not exist
	// must stop the process, not create an empty database there.
	t.Run("refuses a path that does not exist", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "not-there.db")
		t.Setenv("DATABASE_PATH", missing)

		_, err := dbPath()
		require.Error(t, err)
		assert.Contains(t, err.Error(), missing)
		assert.Contains(t, err.Error(), "does not exist")
	})
}
