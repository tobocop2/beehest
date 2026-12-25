// Package gitexectest gives the tests of the packages above gitexec the guard that beehest makes at its start.
package gitexectest

import (
	"context"
	"errors"
	"os"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
	"github.com/tobocop2/beehest/internal/sandbox/landlock"
)

// errNone is the lookup error of Unconfined.
var errNone = errors.New("no enforcer in this test")

// Main returns the exit code of the test binary of a package whose tests use Guard: that of the tests m, or that of the Landlock helper when beehest
// started the binary as the helper. The TestMain of the package ends the process with it.
func Main(m interface{ Run() int }) int {
	code, helper := landlock.RunHelper(os.Args, os.Stderr)
	if !helper {
		code = m.Run()
	}

	return code
}

// Unconfined returns the guard of a machine with no enforcer, for projects with the sandbox off: git is the program that the PATH of the test finds.
func Unconfined() gitexec.Guard {
	return gitexec.NewGuard(func(context.Context) (gitreads.Tools, error) { return gitreads.Tools{}, errNone }, func(string) bool { return true }, &gitexec.Folders{})
}

// Guard returns a guard over the enforcer and the git of this machine, for projects with the sandbox on. On Linux the test binary starts the Landlock helper,
// so a package whose tests use the guard calls Main in its TestMain.
func Guard() gitexec.Guard {
	return gitexec.NewGuard(gitreads.EngineTools(config.ProcessEnv()["PATH"]), func(string) bool { return false }, &gitexec.Folders{})
}
