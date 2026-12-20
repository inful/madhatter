package database

import (
	"errors"
	"fmt"
	"io"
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
// So the running server holds a lock on a file next to its database,
// and a restore refuses to run while the lock is held.
//
// The claim on the database is the LOCK on that file, not the pid
// written in it. The kernel releases a file lock when the holder
// dies, so a lock left behind by a crashed server is free — and a
// pid the operating system has since handed to another process
// cannot make a dead server look alive. (The pid check could: it
// said "the server is running" for ever, so the server refused to
// start and every restore was refused with it.)
//
// The pid stays in the file for the error message: it names the
// server the operator has to stop.
//
// The file is created with 0600: it names a process, and the
// database path is not everybody's business.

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
	// file is the open lock file. It stays open for the lifetime of
	// the lock: the kernel releases the lock when the file is closed.
	file *os.File
}

// AcquireServerLock takes the lock for the database at dbPath. The
// caller holds it for the lifetime of the server.
//
// A lock left behind by a crashed server is taken over (the kernel
// released it with the dead process); a lock held by a live process
// is refused.
func AcquireServerLock(dbPath string) (*ServerLock, error) {
	path := LockPath(dbPath)
	if path == "" {
		// The in-memory database has no file, so there is nothing to
		// lock. The returned lock holds nothing.
		return &ServerLock{}, nil
	}

	f, pid, held, err := acquireLockFile(path)
	if err != nil {
		return nil, fmt.Errorf("create the server lock %s: %w", path, err)
	}
	if held {
		if pid <= 0 {
			return nil, fmt.Errorf("%w: the database %s is locked (%s does not name a process) — stop the server and remove the lock file", ErrServerRunning, dbPath, path)
		}
		return nil, fmt.Errorf("%w: the database %s is in use by the server running as pid %d", ErrServerRunning, dbPath, pid)
	}

	// The lock is ours. Record the holder, so the error message can
	// name it, and tighten the mode: the file names a process.
	if err := writeLockPID(f, os.Getpid()); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("write the server lock %s: %w", path, err)
	}
	tightenPermissions(path)

	return &ServerLock{path: path, pid: os.Getpid(), file: f}, nil
}

// Release removes the lock file. Releasing a lock that is already
// gone is not an error.
func (l *ServerLock) Release() error {
	if l == nil || l.path == "" {
		return nil
	}
	// The file goes first: the lock is released when it is closed,
	// and a server that starts in between must find a free path
	// rather than a file it cannot lock.
	if err := os.Remove(l.path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove the server lock %s: %w", l.path, err)
	}
	if l.file != nil {
		_ = l.file.Close()
	}
	return nil
}

// CheckServerLock reports whether the database at dbPath is in use by
// a running server. It returns nil when the database is free, and an
// error naming the holder otherwise.
//
// A lock left behind by a crashed server does not block: the kernel
// released the lock with the dead process.
func CheckServerLock(dbPath string) error {
	path := LockPath(dbPath)
	if path == "" {
		return nil
	}

	// The lock file is the claim: without it there is no server.
	//nolint:gosec // G304: the path is the lock file next to the operator's own database file.
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read the server lock %s: %w", path, err)
	}

	pid, held, err := lockHolder(path)
	if err != nil {
		return fmt.Errorf("read the server lock %s: %w", path, err)
	}
	if !held {
		return nil
	}
	if pid <= 0 {
		return fmt.Errorf("%w: the database %s is locked (%s does not name a process) — stop the server and remove the lock file", ErrServerRunning, dbPath, path)
	}
	return fmt.Errorf("%w: the database %s is in use by the server running as pid %d — stop it before restoring", ErrServerRunning, dbPath, pid)
}

// readLockPID reads the pid out of the lock file at path. It returns
// 0 when the file does not hold one.
func readLockPID(path string) int {
	//nolint:gosec // G304: the path is the lock file next to the operator's own database file.
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return parsePID(data)
}

// writeLockPID records the pid of the lock holder in the open lock
// file.
func writeLockPID(f *os.File, pid int) error {
	if err := f.Truncate(0); err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	_, err := fmt.Fprintf(f, "%d\n", pid)
	return err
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
