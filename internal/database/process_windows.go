//go:build windows

package database

// processAlive reports whether a process with the given pid exists.
//
// Windows has no signal 0, so the check cannot be made. A lock is
// therefore treated as held: the operator removes the lock file by
// hand if a crashed server left one behind.
func processAlive(int) bool {
	return true
}
