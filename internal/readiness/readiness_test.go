package readiness_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/readiness"
)

// printing is a Shell that answers each call with the next text of out, and records the scripts.
func printing(scripts *[]string, out ...string) readiness.Shell {
	return func(_ context.Context, script string) (string, error) {
		*scripts = append(*scripts, script)

		return out[min(len(*scripts), len(out))-1], nil
	}
}

// sh runs the script in a real POSIX shell.
func sh(ctx context.Context, script string) (string, error) {
	out, err := exec.CommandContext(ctx, "sh", "-c", script).CombinedOutput() //nolint:gosec // the test runs the script of the package

	return string(out), err
}

func TestPrograms_NamesEachProgramThatTheShellDoesNotFind(t *testing.T) {
	t.Parallel()

	needs := model.Needs{Programs: []string{"sh", "beehest-no-such-program", "o'dd name"}}

	err := readiness.Programs(t.Context(), needs, `the build host "b"`, sh)

	require.ErrorIs(t, err, readiness.ErrMissing)
	require.ErrorContains(t, err, `beehest-no-such-program, o'dd name not on the PATH of the gate on the build host "b"`)
	require.ErrorContains(t, err, "needs.programs or needs.setup")
}

func TestPrograms_PassesWhenTheSetupOfTheProjectPutsTheProgramOnThePath(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	_, err := sh(t.Context(), "printf '#!/bin/sh\\n' > "+dir+"/beehest-tool && chmod +x "+dir+"/beehest-tool")
	require.NoError(t, err)

	needs := model.Needs{Programs: []string{"beehest-tool"}}
	require.ErrorIs(t, readiness.Programs(t.Context(), needs, "p", sh), readiness.ErrMissing)

	for _, setup := range []string{"export PATH=" + dir + ":$PATH && ", "export PATH=" + dir + ":$PATH"} {
		needs.Setup = setup
		require.NoError(t, readiness.Programs(t.Context(), needs, "p", sh), setup)
	}
}

func TestPrograms_AScriptThatDoesNotReachItsEndIsNotChecked(t *testing.T) {
	t.Parallel()

	for name, run := range map[string]readiness.Shell{
		"the setup fails":     sh,
		"the host is silent":  func(context.Context, string) (string, error) { return "", errors.New("connection refused") },
		"the output is empty": func(context.Context, string) (string, error) { return "", nil },
	} {
		err := readiness.Programs(t.Context(), model.Needs{Programs: []string{"sh"}, Setup: "false && "}, "p", run)

		require.ErrorIs(t, err, readiness.ErrNotChecked, name)
		require.NotErrorIs(t, err, readiness.ErrMissing, name)
	}
}

func TestGit_StartsGitByPathByNameAndAtTheStartOfAPipe(t *testing.T) {
	t.Parallel()

	var scripts []string

	require.NoError(t, readiness.Git(t.Context(), "/a b/git", printing(&scripts, "plan\ngit version 2.50.0\n")))
	assert.Equal(t, []string{"'/a b/git' --version", "git --version", "git --version | head -n 1"}, scripts)
}

func TestGit_RefusesACallThatDoesNotRunTheFirstGit(t *testing.T) {
	t.Parallel()

	const newer = "git version 2.50.0\n"

	for name, out := range map[string][]string{
		"`/w/bin/git --version`":      {"sh: /w/bin/git: Operation not permitted\n"},
		"`git --version` does":        {newer, "sh: git: not found\n"},
		"`git --version | head -n 1`": {newer, newer, "zsh: operation not permitted: git\n"},
	} {
		var scripts []string

		err := readiness.Git(t.Context(), "/w/bin/git", printing(&scripts, out...))

		require.ErrorIs(t, err, readiness.ErrSandboxGit, name)
		require.ErrorContains(t, err, strings.TrimSuffix(name, " does"))
		require.ErrorContains(t, err, "Add /w/bin to sandbox_read")
		assert.Len(t, scripts, len(out), name)
	}
}

func TestGit_AShellThatStartsAnotherGitByNamePasses(t *testing.T) {
	t.Parallel()

	var scripts []string

	require.NoError(t, readiness.Git(t.Context(), "/w/bin/git", printing(&scripts, "git version 2.50.0\n", "git version 2.36.1\n", "git version 2.36.1\n")))
	assert.Len(t, scripts, 3)
}

func TestGit_RefusesAPipeThatStartsAnotherProgramThanAPlainCall(t *testing.T) {
	t.Parallel()

	var scripts []string

	err := readiness.Git(t.Context(), "/w/bin/git", printing(&scripts, "git version 2.50.0\n", "git version 2.50.0\n", "git version 2.36.1\n"))

	require.ErrorIs(t, err, readiness.ErrSandboxGit)
	require.ErrorContains(t, err, "`git --version` and `git --version | head -n 1` run different programs there")
	require.ErrorContains(t, err, "Add /w/bin to sandbox_read")
}

func TestGit_ASandboxThatDoesNotStartIsNoPass(t *testing.T) {
	t.Parallel()

	err := readiness.Git(t.Context(), "/g", func(context.Context, string) (string, error) { return "", errors.New("no sandbox starts") })

	require.ErrorIs(t, err, readiness.ErrNotChecked)
	require.ErrorContains(t, err, "no sandbox starts")
}

func TestOutsideHome_KeepsAFolderThatOpensNoPartOfTheHomeFolder(t *testing.T) {
	t.Parallel()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	home, tools := filepath.Join(root, "users", "me"), filepath.Join(root, "tools")
	require.NoError(t, os.MkdirAll(filepath.Join(home, "bin"), 0o700))
	require.NoError(t, os.MkdirAll(tools, 0o700))

	link, intoHome := filepath.Join(root, "link"), filepath.Join(root, "into-home")
	require.NoError(t, os.Symlink(tools, link))
	require.NoError(t, os.Symlink(filepath.Join(home, "bin"), intoHome))

	open := readiness.OutsideHome(home, []string{
		tools, link, intoHome, home, filepath.Join(home, "bin"), filepath.Join(root, "users"), root, filepath.Join(root, "absent"), "", ".",
	})

	assert.Equal(t, []string{tools, link, tools}, open)
}
