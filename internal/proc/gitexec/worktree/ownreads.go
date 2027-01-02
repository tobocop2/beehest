package worktree

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// OwnReads is what the owner command reads of git for one project: the tip of its base branch, and the change of a head against that tip in its clone.
type OwnReads struct {
	Project config.Project
	Forges  func(model.Project) (forge.Forge, error)
	Clones  Clones
	// Disk refuses a start when the free space of the machine is under the floor of the project.
	Disk func(ctx context.Context, project string) error
}

// Tip makes the clone of the project when it is missing and reads the commit at the tip of the base branch at the source of the project.
func (o OwnReads) Tip(ctx context.Context, base string) (string, error) {
	if err := o.Disk(ctx, o.Project.Name); err != nil {
		return "", fmt.Errorf("make the clone of project %s: %w", o.Project.Name, err)
	}

	remote, err := CloneSource(o.Project.Project, o.Forges)
	if err != nil {
		return "", err
	}

	if err := (CloneLock{Repos: o.Clones.Repos}).Hold(ctx, o.Project.Name, func(clone string) error { return o.Clones.Clone(ctx, o.Project, clone) }); err != nil {
		return "", err
	}

	tip, err := o.Clones.BaseTip(ctx, o.Project.Name, remote, base)
	if err != nil {
		return "", fmt.Errorf("read the base branch %q: %w", base, err)
	}

	return tip, nil
}

// Read fetches the head and the tip from the source of the project into its clone, and returns the runner of the clone.
func (o OwnReads) Read(ctx context.Context, tip, head string) (proc.Runner, error) { //nolint:ireturn // the trees contract of the engine returns the runner interface
	remote, err := CloneSource(o.Project.Project, o.Forges)
	if err != nil {
		return nil, err
	}

	for _, sha := range []string{head, tip} {
		if err := o.Clones.FetchCommit(ctx, o.Project.Name, remote, sha); err != nil {
			return nil, fmt.Errorf("fetch the commit %s: %w", sha, err)
		}
	}

	return o.Clones.Git(filepath.Join(o.Clones.Repos, model.SafeName(o.Project.Name))), nil
}

// Contains says whether head contains tip. A head behind the base was never gated over the code that the base has now.
func (o OwnReads) Contains(ctx context.Context, git proc.Runner, tip, head string) (bool, error) {
	out := git.Run(proc.WithReadOnly(ctx), []string{"merge-base", "--is-ancestor", tip, head})
	if out.ExitCode == 1 {
		return false, nil
	}

	return true, GitExit("merge-base", o.Project.Name, out)
}

// noRenames makes git diff show a rename as a delete of the old path and an add of the new one.
const noRenames = "--no-renames"

// RawChange is the output of git diff --raw -z of head against tip, the tip of the base branch, with the error of a git call that failed.
// A rename shows as a delete of the old path and an add of the new path, so no path hides in it.
func (o OwnReads) RawChange(ctx context.Context, git proc.Runner, tip, head string) (string, error) {
	raw := git.Run(proc.WithReadOnly(ctx), []string{"diff", noRenames, "--raw", "-z", tip + "..." + head})

	return raw.Stdout, GitExit("diff", o.Project.Name, raw)
}

// TextChange is the text of the change of head against tip, the tip of the base branch.
func (o OwnReads) TextChange(ctx context.Context, git proc.Runner, tip, head string) (string, error) {
	text := git.Run(proc.WithReadOnly(ctx), []string{"diff", noRenames, "--no-color", "--no-ext-diff", "--no-textconv", tip + "..." + head})

	return text.Stdout, GitExit("diff", o.Project.Name, text)
}
