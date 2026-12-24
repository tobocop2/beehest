//go:build !linux

package proc

import (
	"context"
	"os/exec"
)

// ProbeScope returns nil: this system has no scope to start.
func ProbeScope() error { return nil }

// Scope leaves cmd as it is and returns nil: this system has no scope to start.
func Scope(context.Context, *exec.Cmd, string) error { return nil }

// ExpectStart returns a started that says yes: this system has no scope that could fail to start.
func ExpectStart(string) (started func() bool, err error) { return func() bool { return true }, nil }

// ScopeAdvice returns "": this system has no scope to start.
func ScopeAdvice() string { return "" }

// StopScope returns nil: this system has no scope to stop.
func StopScope(context.Context, string) error { return nil }

// CapMeaning says in words what max_new_processes limits on this system. It is a format with the cap as its one number.
// This system has no counter for one tree, so a step with max_new_processes uses the per-user limit of ExecRunner.
const CapMeaning = "the process count of the user at the start plus %d, shared with the other programs of the user"
