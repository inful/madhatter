//go:build !windows

package database

import (
	"errors"
	"os"
	"syscall"
)

// acquireLockFile takes the server lock on the lock file at path.
//
// The claim on the database is the kernel's lock on the file: the
// kernel releases it when the holder dies, so a lock left behind by a
// crashed server is free — and a pid the operating system has since
// handed to another process cannot make a dead server look alive.
//
// The file stays open for the lifetime of the lock: the kernel
// releases the lock when it is closed.
//
// It reports the pid of the holder when another live process holds
// the lock.
func acquireLockFile(path string) (*os.File, int, bool, error) {
	//nolint:gosec // G304: the path is the lock file next to the operator's own database file.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, privateFileMode)
	if err != nil {
		return nil, 0, false, err
	}

	switch err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); {
	case err == nil:
		return f, 0, false, nil
	case errors.Is(err, syscall.EWOULDBLOCK):
		// Another live process holds the lock.
		pid := readLockPID(path)
		_ = f.Close()
		return nil, pid, true, nil
	default:
		_ = f.Close()
		return nil, 0, false, err
	}
}

// lockHolder reports the pid recorded in the lock file at path and
// whether another live process holds the lock.
//
// The kernel's lock answers it: it is released when the holder dies,
// so a leftover lock file is free and a reused pid changes nothing.
// The shared lock is enough for the question — it is compatible with
// other shared locks, so two restores can ask at the same time — and
// it is incompatible with the exclusive lock the server holds.
func lockHolder(path string) (int, bool, error) {
	pid := readLockPID(path)

	//nolint:gosec // G304: the path is the lock file next to the operator's own database file.
	f, err := os.OpenFile(path, os.O_RDWR, privateFileMode)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, false, nil
		}
		return 0, false, err
	}
	defer func() { _ = f.Close() }()

	switch err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); {
	case err == nil:
		// Nobody holds the exclusive lock: the database is free.
		return pid, false, nil
	case errors.Is(err, syscall.EWOULDBLOCK):
		return pid, true, nil
	default:
		return pid, false, err
	}
}
