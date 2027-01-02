// Package readiness finds what a run needs before its first agent step: the programs that the gate calls, and a git that starts in the sandbox.
package readiness

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// Shell runs a script on one machine and returns what it printed. A script that a time limit or a cancel ended is an error.
type Shell func(ctx context.Context, script string) (string, error)

var (
	// ErrNotChecked is the cause when a check did not run, such as on a host that does not answer. A run goes on and checks again.
	ErrNotChecked = errors.New("not checked")
	// ErrUnsupported is the cause when beehest has no way to run a check. A run goes on.
	ErrUnsupported = errors.New("beehest cannot check this here")
	// ErrUnread is the cause when the agent cannot read a path that the project lists for it. A run goes on.
	ErrUnread = errors.New("the agent cannot read the path")
	// ErrMissing is the cause when the gate would not find a program. A run stops.
	ErrMissing = errors.New("the gate would not find a program")
	// ErrSandboxGit is the cause when git does not start in an agent step because the sandbox closes its folder or a Mac has no developer folder. A run stops.
	ErrSandboxGit = errors.New("git does not start in the sandbox of an agent step")
	// ErrGitDoubt is the cause when git can fail in an agent step and the check cannot tell for certain. A run goes on.
	ErrGitDoubt = errors.New("git can fail in an agent step")
)

// Finding is the result of one check. A nil Err is a pass.
type Finding struct {
	Name string
	Err  error
}

// Stops says whether the finding ends a run: the check saw the fault. A check that did not run, or that is in doubt, ends none.
func (f Finding) Stops() bool {
	return errors.Is(f.Err, ErrMissing) || errors.Is(f.Err, ErrSandboxGit)
}

const (
	gitVersion = "git version "
	closedMark = "beehest-closed"
	plainGit   = "git --version"
	pipedGit   = "git --version | head -n 1"
)

// Programs looks for each program that the project needs, in one script that starts with the setup text of the project. place names the machine.
func Programs(ctx context.Context, needs model.Needs, place string, run Shell) error {
	mark := "beehest-" + rand.Text()

	out, err := run(ctx, programScript(needs, mark))
	if err != nil {
		return fmt.Errorf("%w: the programs on %s: %w", ErrNotChecked, place, err)
	}

	missing, ended := missingOf(out, mark)
	if !ended {
		return fmt.Errorf("%w: the programs on %s: the check did not run to its end. Look at needs.setup in the project file. It printed: %s", ErrNotChecked, place, strings.TrimSpace(out))
	}

	if len(missing) == 0 {
		return nil
	}

	return fmt.Errorf("%w: %s not on the PATH of the gate on %s. Install it there, or change needs.programs or needs.setup in the project file", ErrMissing, strings.Join(missing, ", "), place)
}

// missingOf returns the names on the line of out that starts with the mark, and whether out has that line.
func missingOf(out, mark string) ([]string, bool) {
	for line := range strings.SplitSeq(out, "\n") {
		if words := strings.Fields(line); len(words) > 0 && words[0] == mark {
			return words[1:], true
		}
	}

	return nil, false
}

// programScript is the setup text of the project, then one `command -v` for each program, then one line with the mark and each missing name. The line is one
// write with a line break on each side, and the mark is new in each script, so no text of the setup can join the line or stand in for it.
// The braces keep the line behind a setup that fails. A program name is one word (the config refuses any other).
func programScript(needs model.Needs, mark string) string {
	words := make([]string, len(needs.Programs))
	for i, name := range needs.Programs {
		words[i] = model.ShellQuote(name)
	}

	return needs.Setup + "\n{ beehest_missing=; for beehest_program in " + strings.Join(words, " ") +
		`; do command -v "$beehest_program" >/dev/null 2>&1 || beehest_missing="$beehest_missing $beehest_program"; done; printf '\n%s%s\n' ` + mark + ` "$beehest_missing"; }`
}

// Git starts git in the sandbox by name, alone and at the start of a pipe. Both print the same git version when the shell starts one git for both.
// path is the first git on the PATH. When the two differ or one fails, the check reads path in the sandbox: a closed path is the cause for certain
// (ErrSandboxGit), and an open one leaves the cause unknown (ErrGitDoubt).
func Git(ctx context.Context, path string, run Shell) error {
	printed, err := each(ctx, run, plainGit, pipedGit)
	if err != nil {
		return err
	}

	if version := versionLine(printed[0]); version != "" && version == versionLine(printed[1]) {
		return nil
	}

	opened, err := each(ctx, run, "(: < "+model.ShellQuote(path)+") 2>/dev/null || echo "+closedMark)
	if err != nil {
		return err
	}

	return gitFault(path, slices.Contains(strings.Split(opened[0], "\n"), closedMark),
		fmt.Sprintf("`%s` printed %q, and `%s` printed %q", plainGit, strings.TrimSpace(printed[0]), pipedGit, strings.TrimSpace(printed[1])))
}

// gitFault is the fault of a git that does not start the same way in each call. saw tells what the calls printed.
func gitFault(path string, closed bool, saw string) error {
	if closed {
		return fmt.Errorf("%w: the sandbox closes %s, the first git on the PATH. Add %s to sandbox_read in the project file, or put another git first on the PATH. %s",
			ErrSandboxGit, path, filepath.Dir(path), saw)
	}

	return fmt.Errorf("%w: the sandbox opens %s, the first git on the PATH, and git does not start the same way in each call. %s", ErrGitDoubt, path, saw)
}

// each runs every script and returns what each printed. The line break before a script keeps its text apart from what the start files of the shell print.
func each(ctx context.Context, run Shell, scripts ...string) ([]string, error) {
	printed := make([]string, len(scripts))

	for i, script := range scripts {
		out, err := run(ctx, "echo; "+script)
		if err != nil {
			return nil, fmt.Errorf("%w: git in the sandbox of an agent step: %w", ErrNotChecked, err)
		}

		printed[i] = out
	}

	return printed, nil
}

// versionLine is the line of out that `git --version` prints, or "" when out has none.
func versionLine(out string) string {
	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(line, gitVersion) {
			return line
		}
	}

	return ""
}
