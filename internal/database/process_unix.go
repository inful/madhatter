//go:build !windows

package database

import (
	"errors"
	"os"
	"syscall"
)

// processAlive reports whether a process with the given pid exists.
//
// The check is a signal 0: it reaches the process without touching
// it. EPERM means the process exists but belongs to another user, so
// it counts as alive.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = proc.Signal(syscall.Signal(0))
	if err == nil {
		return true
	}
	return errors.Is(err, os.ErrPermission)
}
