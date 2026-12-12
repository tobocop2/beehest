package model

import "time"

// Window is one quota window: its name, the percent used, and when it resets. A zero ResetsAt means the server gave no time.
type Window struct {
	Name     string
	Percent  float64
	ResetsAt time.Time
}

// WindowSpec is a quota window that an agent declares: the name that a pool cap uses, and the cap that applies when the config sets none.
type WindowSpec struct {
	Name       string
	DefaultMax float64
}

// Usage holds the windows the runner pool decides on, from the shortest to the longest. The pool compares the last window first.
type Usage struct {
	Windows []Window
}

// Reading is the usage of one runner, or the reason it could not be read. Build one with Known or Unknown.
type Reading struct {
	usage  Usage
	reason string
	known  bool

	needsLogin bool
}

// Known returns a reading that holds usage.
func Known(usage Usage) Reading {
	return Reading{usage: usage, known: true}
}

// Unknown returns a reading that holds the reason the usage could not be read.
func Unknown(reason string) Reading {
	return Reading{reason: reason}
}

// UnknownLogin returns an unknown reading that waiting does not fix: the runner has no usable login, or the system has no layer that confines the CLI of the read.
// The reason says what to do.
func UnknownLogin(reason string) Reading {
	return Reading{reason: reason, needsLogin: true}
}

// NeedsLogin says whether the usage is unknown for a reason that waiting does not fix: a runner with no usable login, or a system with no layer that confines the CLI.
func (r Reading) NeedsLogin() bool {
	return r.needsLogin
}

// Usage returns the usage and whether the reading holds one.
func (r Reading) Usage() (Usage, bool) {
	return r.usage, r.known
}

// Reason says why the usage is unknown. A reading that holds usage has no reason.
func (r Reading) Reason() string {
	if r.known {
		return ""
	}

	if r.reason == "" {
		return "no reading"
	}

	return r.reason
}
