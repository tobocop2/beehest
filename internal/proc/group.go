package proc

import (
	"errors"
	"syscall"
)

// ErrNoProcess is returned by StartTime when no process has the given id.
var ErrNoProcess = errors.New("no such process")

// GroupLives reports whether the process group with the given id has a process that the user of this program can stop.
func GroupLives(pgid int) bool {
	return syscall.Kill(-pgid, 0) == nil
}
