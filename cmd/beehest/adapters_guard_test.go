package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

func TestAdaptersGuard_WithNoEnforcerOnlyAProjectWithItsSandboxOffRunsGit(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "calls")
	require.NoError(t, exectest.Write(filepath.Join(bin, "git"), "#!/bin/sh\necho \"$PWD $@\" >> "+log+"\n"))
	t.Setenv("PATH", strings.Join([]string{bin, "/usr/bin", "/bin"}, string(os.PathListSeparator)))

	table := adapters{
		gitTools: func(context.Context) (gitreads.Tools, error) {
			return gitreads.Tools{}, sandbox.ErrUnavailable
		},
		gitFolders: &gitexec.Folders{},
	}
	guard := table.guard(map[string]config.Project{
		"open.app":  {Project: model.Project{Name: "open.app", Sandbox: model.SandboxOff}},
		"boxed.app": {Project: model.Project{Name: "boxed.app", Sandbox: model.SandboxOn}},
	})
	repos := t.TempDir()

	// The folder of a project has the safe form of its name, and a lane adds the item.
	for folder, runs := range map[string]bool{
		model.SafeName("open.app"):                              true,
		model.SafeName("open.app") + gitexec.LaneMark + "item":  true,
		model.SafeName("boxed.app"):                             false,
		model.SafeName("boxed.app") + gitexec.LaneMark + "item": false,
		"removed": false,
	} {
		dir := filepath.Join(repos, folder)
		require.NoError(t, os.MkdirAll(filepath.Join(dir, ".git"), 0o700))

		out := gitexec.NewRepositories(repos, guard).Runner(dir, 0).Run(t.Context(), []string{"status"})

		calls, err := os.ReadFile(log) //nolint:gosec // a file of the test
		require.NoError(t, err, "the read of the clone settings comes first and needs no enforcer")

		ran := slices.ContainsFunc(strings.Split(string(calls), "\n"), func(call string) bool {
			return strings.Contains(call, "/"+folder+" ") && strings.HasSuffix(call, " status")
		})
		assert.Equal(t, runs, ran, folder)

		if runs {
			require.NoError(t, out.SetupErr, folder)

			continue
		}

		require.ErrorIs(t, out.SetupErr, sandbox.ErrUnavailable, folder)
	}
}
