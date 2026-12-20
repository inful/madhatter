package database

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// The server lock.
//
// A restore rewrites every table of the live database — the sessions,
// the notification outbox, the WFH requests, the assignments — inside
// one transaction. Done while the server runs, that logs everybody
// out, loses the queued notifications, and races the background jobs
// that keep writing into the database while it is overwritten.
//
// So the running server holds a lock file next to its database, and a
// restore refuses to run while the lock is held.
//
// The lock file records the pid of the holder, so a lock left behind
// by a crashed server is recognized as stale: the next server start
// takes it over, and a restore is not blocked by it. A lock whose
// holder is alive blocks the restore.
//
// The file is created with 0600: it names a process, and the database
// path is not everybody's business.

// ErrServerRunning is returned when an operation needs the database
// to itself but a running server holds the lock.
var ErrServerRunning = errors.New("the server is running")

// LockPath returns the path of the lock file that belongs to a
// database file. The in-memory database has no file, so it has no
// lock either.
func LockPath(dbPath string) string {
	if dbPath == "" || dbPath == ":memory:" || strings.HasPrefix(dbPath, "file:") {
		return ""
	}
	return dbPath + ".lock"
}

// ServerLock is the lock a running server holds on its database file.
type ServerLock struct {
	path string
	pid  int
}

// AcquireServerLock takes the lock for the database at dbPath. The
// caller holds it for the lifetime of the server.
//
// A lock left behind by a crashed server is taken over (the pid in
// the file is gone); a lock held by a live process is refused.
func AcquireServerLock(dbPath string) (*ServerLock, error) {
	path := LockPath(dbPath)
	if path == "" {
		// The in-memory database has no file, so there is nothing to
		// lock. The returned lock holds nothing.
		return &ServerLock{}, nil
	}

	pid, held, err := lockHolder(path)
	if err != nil {
		return nil, err
	}
	if held {
		return nil, fmt.Errorf("%w: the database %s is in use by the server running as pid %d", ErrServerRunning, dbPath, pid)
	}
	if pid != 0 {
		// Stale: the server that wrote the lock is gone. Remove the
		// file so the lock can be taken.
		_ = os.Remove(path)
	}

	//nolint:gosec // G304: the path is derived from the operator's own database file.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, privateFileMode)
	if err != nil {
		if os.IsExist(err) {
			return nil, fmt.Errorf("%w: the database %s is in use by another server", ErrServerRunning, dbPath)
		}
		return nil, fmt.Errorf("create the server lock %s: %w", path, err)
	}

	if _, err := fmt.Fprintf(f, "%d\n", os.Getpid()); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("write the server lock %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return nil, fmt.Errorf("close the server lock %s: %w", path, err)
	}

	return &ServerLock{path: path, pid: os.Getpid()}, nil
}

// Release removes the lock file. Releasing a lock that is already
// gone is not an error.
func (l *ServerLock) Release() error {
	if l == nil || l.path == "" {
		return nil
	}
	if err := os.Remove(l.path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove the server lock %s: %w", l.path, err)
	}
	return nil
}

// PID returns the pid recorded in the lock.
func (l *ServerLock) PID() int {
	if l == nil {
		return 0
	}
	return l.pid
}

// CheckServerLock reports whether the database at dbPath is in use by
// a running server. It returns nil when the database is free, and an
// error naming the holder otherwise.
//
// A lock left behind by a crashed server does not block: the holder
// is gone, so the database is free.
func CheckServerLock(dbPath string) error {
	path := LockPath(dbPath)
	if path == "" {
		return nil
	}

	pid, held, err := lockHolder(path)
	if err != nil {
		return err
	}
	if !held {
		return nil
	}
	if pid == 0 {
		return fmt.Errorf("%w: the database %s is locked (%s does not name a process) — stop the server and remove the lock file", ErrServerRunning, dbPath, path)
	}
	return fmt.Errorf("%w: the database %s is in use by the server running as pid %d — stop it before restoring", ErrServerRunning, dbPath, pid)
}

// lockHolder inspects a lock file. It returns the pid recorded in it
// and whether the lock counts as held: a lock whose process is gone
// is stale and does not hold. A pid of zero means the file does not
// name a process — it was truncated, or something else wrote it — and
// the lock is treated as held, so the operator has to look at it.
func lockHolder(path string) (int, bool, error) {
	//nolint:gosec // G304: the path is the lock file next to the operator's own database file.
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("read the server lock %s: %w", path, err)
	}

	pid := parsePID(data)
	if pid <= 0 {
		// The file does not name a process: it was truncated, or
		// something else wrote it. The lock counts as held, so the
		// operator has to look at it.
		return 0, true, nil
	}
	if !processAlive(pid) {
		return pid, false, nil
	}
	return pid, true, nil
}

// parsePID reads the pid out of a lock file. It returns 0 when the
// file does not hold one.
func parsePID(data []byte) int {
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0
	}
	return pid
}
