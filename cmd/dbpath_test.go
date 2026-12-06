package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestDbPath pins the DATABASE_PATH contract. The variable is set in
// the OKE deployment; when nothing read it, the app silently used the
// process working directory instead, so changing either one opened a
// second, empty database.
func TestDbPath(t *testing.T) {
	t.Run("falls back to the historical default", func(t *testing.T) {
		t.Setenv("DATABASE_PATH", "")
		assert.Equal(t, supportRotaDBPath, dbPath())
	})

	t.Run("honors DATABASE_PATH", func(t *testing.T) {
		t.Setenv("DATABASE_PATH", "/home/madhatter/madhatter.db")
		assert.Equal(t, "/home/madhatter/madhatter.db", dbPath())
	})

	t.Run("ignores a whitespace-only value", func(t *testing.T) {
		t.Setenv("DATABASE_PATH", "   ")
		assert.Equal(t, supportRotaDBPath, dbPath())
	})
}
