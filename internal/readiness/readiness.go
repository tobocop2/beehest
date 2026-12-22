// Package readiness finds what a run needs before its first agent step: the programs that the gate calls, and a git that starts in the sandbox.
package readiness

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// Shell runs a script on one machine and returns what it printed.
type Shell func(ctx context.Context, script string) (string, error)

var (
	// ErrNotChecked is the cause when a check did not run, such as on a host that does not answer.
	ErrNotChecked = errors.New("not checked")
	// ErrUnsupported is the cause when beehest has no way to run a check. A run goes on.
	ErrUnsupported = errors.New("beehest cannot check this here")
	// ErrMissing is the cause when the gate would not find a program.
	ErrMissing = errors.New("the gate would not find a program")
	// ErrSandboxGit is the cause when git does not start in the sandbox of an agent step.
	ErrSandboxGit = errors.New("git does not start in the sandbox of an agent step")
)

// Finding is the result of one check. A nil Err is a pass.
type Finding struct {
	Name string
	Err  error
}

const (
	missingMark = "beehest-missing "
	checkedMark = "beehest-checked"
	gitVersion  = "git version "
)

// Programs looks for each program that the project needs, in one script that starts with the setup text of the project. place names the machine.
func Programs(ctx context.Context, needs model.Needs, place string, run Shell) error {
	out, err := run(ctx, programScript(needs))
	if err != nil {
		return fmt.Errorf("%w: the programs on %s: %w", ErrNotChecked, place, err)
	}

	lines := strings.Split(out, "\n")
	if !slices.Contains(lines, checkedMark) {
		return fmt.Errorf("%w: the programs on %s: the check did not run to its end. Look at needs.setup in the project file. It printed: %s", ErrNotChecked, place, strings.TrimSpace(out))
	}

	missing := missingOf(lines)
	if len(missing) == 0 {
		return nil
	}

	return fmt.Errorf("%w: %s not on the PATH of the gate on %s. Install it there, or change needs.programs or needs.setup in the project file", ErrMissing, strings.Join(missing, ", "), place)
}

// missingOf returns the names that the lines of the script report as missing.
func missingOf(lines []string) []string {
	var missing []string

	for _, line := range lines {
		if name, found := strings.CutPrefix(line, missingMark); found {
			missing = append(missing, name)
		}
	}

	return missing
}

// programScript is the setup text of the project, then one `command -v` for each program. The braces keep the end line behind a setup that fails.
func programScript(needs model.Needs) string {
	words := make([]string, len(needs.Programs))
	for i, name := range needs.Programs {
		words[i] = model.ShellQuote(name)
	}

	return needs.Setup + "\n{ for p in " + strings.Join(words, " ") + `; do command -v "$p" >/dev/null 2>&1 || printf '` + missingMark + `%s\n' "$p"; done; echo ` + checkedMark + "; }"
}

// Git starts git in the sandbox three times: by path, which is the first git on the PATH, by name, and by name at the start of a pipe. Each start prints a
// git version, and the two starts by name print the same one. The start by path can differ from them: a startup file of the shell can put another git first.
func Git(ctx context.Context, path string, run Shell) error {
	plain, piped := "git --version", "git --version | head -n 1"
	printed := map[string]string{}

	for _, call := range []string{model.ShellQuote(path) + " --version", plain, piped} {
		out, err := run(ctx, call)
		if err != nil {
			return fmt.Errorf("%w: git in the sandbox of an agent step: %w", ErrNotChecked, err)
		}

		if printed[call] = versionLine(out); printed[call] == "" {
			return fmt.Errorf("%w: `%s` does not run %s there. Add %s to sandbox_read in the project file, or put another git first on the PATH. It printed: %s", ErrSandboxGit, call, path, filepath.Dir(path), strings.TrimSpace(out))
		}
	}

	if printed[plain] != printed[piped] {
		return fmt.Errorf("%w: `%s` and `%s` run different programs there. Add %s to sandbox_read in the project file, or put another git first on the PATH. They printed: %s, and %s", ErrSandboxGit, plain, piped, filepath.Dir(path), printed[plain], printed[piped])
	}

	return nil
}

// OutsideHome returns each absolute folder of folders that is there and does not open the home folder or a part of it, with the folder that it links to.
func OutsideHome(home string, folders []string) []string {
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}

	var open []string

	for _, folder := range folders {
		resolved, err := filepath.EvalSymlinks(folder)
		if err == nil && filepath.IsAbs(folder) && !within(resolved, home) && !within(home, resolved) {
			open = append(open, folder)
			if resolved != folder {
				open = append(open, resolved)
			}
		}
	}

	return open
}

// within says whether path is folder or lies in it.
func within(path, folder string) bool {
	rest, err := filepath.Rel(folder, path)

	return err == nil && filepath.IsLocal(rest)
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
