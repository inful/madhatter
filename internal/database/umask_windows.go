//go:build windows

package database

// setPrivateUmask does nothing on Windows, which has no umask — and
// no POSIX file modes to protect either.
func setPrivateUmask() {}
