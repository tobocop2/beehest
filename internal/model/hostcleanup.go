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
	// CleanupUnrecorded means that the host has no usable record of the command that was to start, so its result is not known. A command whose start cannot be kept does not run.
	CleanupUnrecorded CleanupState = "unrecorded"
	// CleanupUnreadable means that the host has a record of a run that beehest cannot read.
	CleanupUnreadable CleanupState = "unreadable"
)

// Cleanup is one run of host.cleanup_command. The times are those of the clock of the host. A time that is not known is zero.
// Recent says that the run is so short ago that no other one starts now. Only then is its result the reason that the host is under its floor.
type Cleanup struct {
	State          CleanupState
	Recent         bool
	Started, Ended time.Time
	Exit           int
	// Ahead is true for a run that is dated after the clock of the host, so the clock went back since then.
	Ahead bool
}
