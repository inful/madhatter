package database

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// deadPID is a pid that cannot be running: the kernel's pid space
// is far smaller, so a signal 0 comes back with "no such process".
const deadPID = 999999999

// TestAcquireServerLock_CreatesPrivateFileWithThePid pins the lock
// file: it sits next to the database, it is readable by its owner
// only, and it records the pid of the holder so a stale lock can be
// told from a live one.
func TestAcquireServerLock_CreatesPrivateFileWithThePid(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "rota.db")

	lock, err := AcquireServerLock(dbPath)
	require.NoError(t, err)
	require.NotNil(t, lock)
	t.Cleanup(func() { _ = lock.Release() })

	info, err := os.Stat(LockPath(dbPath))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(),
		"the lock file must be readable by its owner only")

	data, err := os.ReadFile(LockPath(dbPath))
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	require.NoError(t, err, "the lock file must record the pid of the holder")
	assert.Equal(t, os.Getpid(), pid)
}

// TestAcquireServerLock_RefusesWhileHeld pins that a second server
// does not start on a database that is already in use.
func TestAcquireServerLock_RefusesWhileHeld(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "rota.db")

	lock, err := AcquireServerLock(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = lock.Release() })

	_, err = AcquireServerLock(dbPath)
	require.Error(t, err, "a second server must not take a held lock")
	assert.Contains(t, err.Error(), "server is running")
}

// TestAcquireServerLock_TakesOverAStaleLock pins the crash case: the
// server died without releasing the lock, and the next start must
// not be blocked by it.
func TestAcquireServerLock_TakesOverAStaleLock(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "rota.db")
	require.NoError(t, os.WriteFile(LockPath(dbPath), []byte(strconv.Itoa(deadPID)), 0o600))

	lock, err := AcquireServerLock(dbPath)
	require.NoError(t, err, "a stale lock must not block the server")
	t.Cleanup(func() { _ = lock.Release() })

	assert.Equal(t, os.Getpid(), lock.pid)
}

// TestCheckServerLock_ReportsTheHolder pins the check the restore
// path uses: it names the server that holds the database, and it
// stays quiet when the database is free.
func TestCheckServerLock_ReportsTheHolder(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "rota.db")

	require.NoError(t, CheckServerLock(dbPath), "a free database must not be reported as locked")

	lock, err := AcquireServerLock(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = lock.Release() })

	err = CheckServerLock(dbPath)
	require.Error(t, err, "a held lock must be reported")
	assert.Contains(t, err.Error(), "server is running")
	assert.Contains(t, err.Error(), strconv.Itoa(os.Getpid()))
}

// TestCheckServerLock_IgnoresAStaleLock pins that a crashed server
// does not keep the database locked: the restore may run.
func TestCheckServerLock_IgnoresAStaleLock(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "rota.db")
	require.NoError(t, os.WriteFile(LockPath(dbPath), []byte(strconv.Itoa(deadPID)), 0o600))

	require.NoError(t, CheckServerLock(dbPath),
		"a lock whose holder is gone must not block a restore")
}

// TestAcquireServerLock_IgnoresAReusedPID pins the crash case the
// pid check could not see.
//
// The lock file survives a crash, and the OS has since handed its pid
// to another process. The pid check said "the server is running", so
// the server refused to start — for ever — and every restore was
// refused with it. The operator was told to stop a process that has
// nothing to do with the rota.
//
// The claim on the database is the lock on the file, not the pid in
// it: the kernel releases the lock when the holder dies, so no pid
// can fake a live holder.
func TestAcquireServerLock_IgnoresAReusedPID(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "rota.db")

	// The pid of a live process — this one — in a lock file that no
	// live process holds: exactly what a crash plus a pid reuse
	// leaves behind.
	require.NoError(t, os.WriteFile(LockPath(dbPath), []byte(strconv.Itoa(os.Getpid())), 0o600))

	lock, err := AcquireServerLock(dbPath)
	require.NoError(t, err, "a lock file whose holder is gone must not block the server")
	t.Cleanup(func() { _ = lock.Release() })

	assert.Equal(t, os.Getpid(), lock.pid)
}

// TestCheckServerLock_IgnoresAReusedPID pins the same case on the
// restore path: a lock file left behind by a crash must not refuse
// the restore, whatever the pid in it says.
func TestCheckServerLock_IgnoresAReusedPID(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "rota.db")
	require.NoError(t, os.WriteFile(LockPath(dbPath), []byte(strconv.Itoa(os.Getpid())), 0o600))

	require.NoError(t, CheckServerLock(dbPath),
		"a lock file whose holder is gone must not block a restore")
}

// TestServerLock_ReleaseRemovesTheFile pins the release: the file
// goes away, so the next server can take the lock.
func TestServerLock_ReleaseRemovesTheFile(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "rota.db")

	lock, err := AcquireServerLock(dbPath)
	require.NoError(t, err)

	require.NoError(t, lock.Release())
	_, err = os.Stat(LockPath(dbPath))
	assert.True(t, os.IsNotExist(err), "the lock file must be gone after the release")

	// Releasing twice is not an error.
	require.NoError(t, lock.Release())
}

// TestLockPath_InMemoryHasNoLock pins that the in-memory database —
// which has no file — has no lock either.
func TestLockPath_InMemoryHasNoLock(t *testing.T) {
	assert.Empty(t, LockPath(":memory:"))
	assert.Empty(t, LockPath(""))
	assert.Equal(t, "rota.db.lock", LockPath("rota.db"))
}
