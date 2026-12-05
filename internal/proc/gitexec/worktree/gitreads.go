package worktree

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

// GitIdentity returns the user.name and the user.email that the git of the engine reads in the repository of git.
func GitIdentity(ctx context.Context, git gitexec.Runner) agent.GitIdentity {
	return agent.GitIdentity{
		Name:  strings.TrimSpace(git.ReadConfig(ctx, "user.name").Stdout),
		Email: strings.TrimSpace(git.ReadConfig(ctx, "user.email").Stdout),
	}
}

// ClosedPaths returns the paths under the work folder that a step may never write: the closed names and the hooks folder that core.hooksPath names.
func ClosedPaths(ctx context.Context, git gitexec.Runner, dir, home string) ([]string, error) {
	paths := make([]string, 0, len(model.ClosedNames())+1)

	for _, name := range model.ClosedNames() {
		paths = append(paths, filepath.Join(dir, name))
	}

	hooks, err := HooksPath(ctx, git, dir, home)
	if err != nil {
		return nil, err
	}

	if hooks != "" {
		paths = append(paths, hooks)
	}

	return paths, nil
}

// HooksPath returns the hooks folder that core.hooksPath names for the repository of git, as an absolute path against dir, or "" when it is not set.
// A clone whose git config cannot be read, or holds a setting outside the allow list, is an error: its hooks folder cannot be read, so no plan can deny it.
func HooksPath(ctx context.Context, git gitexec.Runner, dir, home string) (string, error) {
	result := git.ReadConfig(ctx, "core.hooksPath")

	if result.SetupErr != nil {
		return "", result.SetupErr
	}

	text := strings.TrimSpace(result.Stdout)
	if result.ExitCode != 0 || text == "" || text == model.GitHooksValue {
		return "", nil
	}

	return filepath.Clean(model.StartAt(model.ExpandHome(text, home), dir)), nil
}
