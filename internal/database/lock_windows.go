//go:build windows

package database

import "os"

// acquireLockFile takes the server lock on the lock file at path.
//
// Windows has no file lock in the standard library, so the claim on
// the database is the file itself: it is created exclusively, and it
// exists while the server runs. A server that crashed leaves the
// file behind, and the operator removes it by hand.
//
// It reports the pid of the holder when the file exists.
func acquireLockFile(path string) (*os.File, int, bool, error) {
	//nolint:gosec // G304: the path is the lock file next to the operator's own database file.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, privateFileMode)
	if err == nil {
		return f, 0, false, nil
	}
	if !os.IsExist(err) {
		return nil, 0, false, err
	}
	return nil, readLockPID(path), true, nil
}

// lockHolder reports the pid recorded in the lock file at path and
// whether it is held.
//
// The file itself is the claim on Windows: it exists while the
// server runs.
func lockHolder(path string) (int, bool, error) {
	pid := readLockPID(path)
	if pid <= 0 {
		// The file does not name a process: it was truncated, or
		// something else wrote it. It still holds the database, so
		// the operator has to look at it.
		return 0, true, nil
	}
	return pid, true, nil
}
