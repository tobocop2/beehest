package worktree

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

// GitIdentity returns the user.name and the user.email that the git of the engine reads in the repository of git.
func GitIdentity(ctx context.Context, git gitexec.Runner) agent.GitIdentity {
	name, nameErr := configValue(ctx, git, "user.name")
	email, emailErr := configValue(ctx, git, "user.email")

	return agent.GitIdentity{Name: name, Email: email, Err: cmp.Or(nameErr, emailErr)}
}

// configValue returns the value of key, or "" when it is not set, which git reports with exit code 1.
func configValue(ctx context.Context, git gitexec.Runner, key string) (string, error) {
	result := git.ReadConfig(ctx, key)
	value := strings.TrimSpace(result.Stdout)

	if result.SetupErr == nil && (result.ExitCode == 0 || result.ExitCode == 1) {
		return value, nil
	}

	return value, fmt.Errorf("cannot read %s of the clone: git config ended with code %d: %s", key, result.ExitCode, strings.TrimSpace(result.Stderr))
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
