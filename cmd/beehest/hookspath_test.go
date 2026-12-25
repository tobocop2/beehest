package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
)

func TestEveryPathToGitRunsWithTheHooksOff(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "calls")
	require.NoError(t, exectest.Write(filepath.Join(bin, "git"), "#!/bin/sh\necho \"$@\" >> "+log+"\n"))
	t.Setenv("PATH", strings.Join([]string{bin, "/usr/bin", "/bin"}, string(os.PathListSeparator)))

	// The folder is a clone in the engine layout, so each path pins its repository. The read of the clone settings comes first and runs no hook.
	state := t.TempDir()
	repos := filepath.Join(state, "repos")
	dir := filepath.Join(repos, "p")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".git"), 0o700))

	cfg := config.Config{Projects: repositoryProject()}
	trees := newWorktrees(cfg.Projects, flow.Options{StateDir: state}, nil, nil, gitexectest.Unconfined())
	require.Equal(t, repos, trees.repos)

	paths := map[string]func() model.CommandResult{
		"the item worktrees": func() model.CommandResult {
			return newWorktrees(nil, flow.Options{StateDir: state}, nil, nil, gitexectest.Unconfined()).git(dir).Run(t.Context(), []string{"status"})
		},
		"the batch and gate": func() model.CommandResult {
			return program.New(cfg, wiringOf(cfg, trees, sandboxFor(t, &fakeEnforcer{}, nil), newAdapters(nil, nil, nil))).Local("p", "git", dir, 0).Run(t.Context(), []string{"status"})
		},
	}

	for name, run := range paths {
		require.NoError(t, os.WriteFile(log, nil, 0o600))
		assert.NoError(t, run().SetupErr, name)
		data, err := os.ReadFile(log) //nolint:gosec // a file of the test
		require.NoError(t, err, name)
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		assert.True(t, strings.HasPrefix(lines[len(lines)-1], strings.Join(gitexec.HooksOff(nil), " ")+" "), "%s ran git with %q", name, data)
	}
}

func TestTheLocalRunnerOfTheWiringPinsGitOfAProjectWithARepositoryToItsClones(t *testing.T) {
	t.Parallel()

	cfg := config.Config{Projects: repositoryProject()}
	trees := newWorktrees(cfg.Projects, flow.Options{StateDir: t.TempDir()}, nil, nil, gitexectest.Guard())
	local := program.New(cfg, wiringOf(cfg, trees, sandboxFor(t, &fakeEnforcer{}, nil), newAdapters(nil, nil, nil))).Local

	got := local("p", "git", t.TempDir(), 0).Run(t.Context(), []string{"status"})

	require.ErrorIs(t, got.SetupErr, gitexec.ErrUnknownRepository, "a folder that is no clone of the project is refused")
}
