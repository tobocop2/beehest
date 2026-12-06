package seatbelt

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// missingProgram is the error of Start for a program that the PATH of the command does not hold.
type missingProgram struct{ err error }

// Error returns the text of the lookup error.
func (m missingProgram) Error() string { return m.err.Error() }

// admit returns the path of the program of cmd, or the error that stops the start: no command, a plan that is not valid, a program that the PATH of the command
// does not hold (a missingProgram error), or an Apple shim that the plan cannot run.
func admit(plan sandbox.Plan, cmd sandbox.Command) (string, error) {
	if len(cmd.Argv) == 0 {
		return "", errors.New("the sandbox plan has no command")
	}

	if err := plan.Check(); err != nil {
		return "", err
	}

	program, err := find(cmd.Argv[0], cmd.Env)
	if err != nil {
		return "", missingProgram{err}
	}

	return program, refuseShim(program, plan)
}

// shimFolder is the folder of the Apple shims, and shimExample is one of them. Every shim in the folder is the same file, so a program is a shim when it is
// the same file as the example.
const (
	shimFolder  = "/usr/bin/"
	shimExample = "/usr/bin/git"
)

// isShim reports whether program is one of the Apple developer-tools shims in /usr/bin (git, make, clang and others). A shim asks xcrun for the real tool.
func isShim(program string) bool {
	if !strings.HasPrefix(program, shimFolder) {
		return false
	}

	a, errA := os.Stat(program)
	b, errB := os.Stat(shimExample)

	return errA == nil && errB == nil && os.SameFile(a, b)
}

// refuseShim returns an error that tells the user what to do when program is a shim and the plan holds no developer folder, and nil otherwise.
func refuseShim(program string, plan sandbox.Plan) error {
	if plan.Developer != "" || !isShim(program) {
		return nil
	}

	return fmt.Errorf("%s is an Apple developer-tools shim. It needs the Xcode or Command Line Tools folder, and this plan has none, "+
		"so it cannot run under the sandbox. Run xcode-select --install, or use the same tool from another folder, such as the one that Homebrew installs, "+
		"and add the folder of its libraries to sandbox_read if the tool needs one", program)
}

// find looks for name in the PATH of env, the way a shell does for the command. A name with a slash is taken as it is.
func find(name string, env []string) (string, error) {
	if strings.Contains(name, "/") {
		return exec.LookPath(name)
	}

	for _, pair := range env {
		// An empty PATH finds nothing: proc.LookPath would take the PATH of beehest for it.
		if paths, ok := strings.CutPrefix(pair, "PATH="); ok && paths != "" {
			if found, err := proc.LookPath(name, paths); err == nil {
				return found, nil
			}
		}
	}

	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}
