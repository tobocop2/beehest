package model

import "time"

// CleanupState says what a run of host.cleanup_command did. The empty state means that there is no command or no record of a run.
type CleanupState string

const (
	// CleanupRunning means that the command runs now.
	CleanupRunning CleanupState = "running"
	// CleanupEnded means that the command ended by itself. Exit is its exit status.
	CleanupEnded CleanupState = "ended"
	// CleanupStopped means that the command did not end by itself.
	CleanupStopped CleanupState = "stopped"
	// CleanupBusy means that the command did not run, because a job holds the host.
	CleanupBusy CleanupState = "waiting"
	// CleanupDrained means that the command did not run, because a person drained the host.
	CleanupDrained CleanupState = "drained"
)

// Cleanup is one run of host.cleanup_command. The times are those of the clock of the host. A time that is not known is zero.
type Cleanup struct {
	State          CleanupState
	Started, Ended time.Time
	Exit           int
}
