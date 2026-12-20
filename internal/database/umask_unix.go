//go:build !windows

package database

import "syscall"

// privateUmask is the umask that makes every file this process
// creates readable by its owner only.
const privateUmask = 0o077

// setPrivateUmask makes every file this process creates readable by
// its owner only.
//
// SQLite creates the WAL and the shared-memory file itself, with the
// process umask — they do not inherit the database file's mode — so
// the umask is the only way to keep them private. A process that
// holds the database holds session tokens and OAuth tokens in it, and
// the WAL holds those pages too.
//
// The umask is not restored: it only ever makes files less
// readable, and the process that opens the database is the process
// that creates the files.
func setPrivateUmask() {
	syscall.Umask(privateUmask)
}
