package exectest

import (
	"errors"
	"os/exec"
	"runtime"
	"testing"
)

// errNoFlock is the failure of a test on a Linux machine with no flock.
var errNoFlock = errors.New("this test runs a host job, which needs flock, and this Linux machine has none")

// Flock reports whether flock is on PATH, for a test that runs a host job. A Linux machine has it, so a missing one there is an error.
func Flock() (bool, error) { return flockOn(runtime.GOOS, exec.LookPath) }

func flockOn(system string, look func(string) (string, error)) (bool, error) {
	_, err := look("flock")
	if err != nil && system == "linux" {
		return false, errNoFlock
	}

	return err == nil, nil
}

// RequireFlock is the one check of a test that runs a host job. It fails the test on a Linux machine with no flock, and skips it on another system with none.
func RequireFlock(tb testing.TB) {
	tb.Helper()

	found, err := Flock()
	requireFlock(tb, found, err)
}

func requireFlock(tb testing.TB, found bool, err error) {
	tb.Helper()

	switch {
	case err != nil:
		tb.Fatal(err)
	case !found:
		tb.Skip("a host job needs flock, which this system does not have")
	}
}
