package worktree

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

// ProjectGit is the git of the engine in the folders of the project Name: pinned to its clones when it has a repository, and the git of the folder itself
// when it has none.
type ProjectGit struct {
	Name   string
	Clones gitexec.Repositories
	Plain  bool
}

// gitAndCommon is the number of lines that `git rev-parse --git-dir --git-common-dir` prints.
const gitAndCommon = 2

// GitOf returns the git of the engine in the folders of the named project, whose clones are in found. Only a project that repository reports with no repository is plain.
func GitOf(repository func(project string) bool, name string, found gitexec.Repositories) ProjectGit {
	return ProjectGit{Name: name, Clones: found, Plain: !repository(name)}
}

// Runner returns the runner of git in dir.
func (g ProjectGit) Runner(dir string, timeout time.Duration) gitexec.Runner {
	if g.Plain {
		return g.Clones.Folder(g.Name, dir, timeout)
	}

	return g.Clones.Runner(dir, timeout)
}

// CopyRecord returns the git folders of the gate copy work: from the records of the clones, or from git in work for a project with no repository.
func (g ProjectGit) CopyRecord(ctx context.Context, work string) (gitexec.Repository, error) {
	if !g.Plain {
		return g.Clones.Of(work)
	}

	result := g.Runner(work, proc.DefaultTimeout).Run(proc.WithReadOnly(ctx), []string{gitRevParse, "--path-format=absolute", "--git-dir", "--git-common-dir"})
	if result.ExitCode != 0 {
		return gitexec.Repository{}, fmt.Errorf("git rev-parse in %s: %s", work, strings.TrimSpace(result.Stderr))
	}

	dirs := strings.Split(strings.TrimSpace(result.Stdout), "\n")
	if len(dirs) != gitAndCommon {
		return gitexec.Repository{}, fmt.Errorf("git rev-parse in %s printed %q, not a git dir and a common dir", work, result.Stdout)
	}

	return gitexec.Repository{GitDir: dirs[0], CommonDir: dirs[1]}, nil
}
