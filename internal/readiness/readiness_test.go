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

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/readiness"
)

const absent = "beehest-no-such-program"

// printing is a Shell that answers each call with the next text of out, and records the scripts.
func printing(scripts *[]string, out ...string) readiness.Shell {
	return func(_ context.Context, script string) (string, error) {
		*scripts = append(*scripts, script)

		return out[min(len(*scripts), len(out))-1], nil
	}
}

// sh runs the script in a real POSIX shell. Both streams go to one text, as in the gate sandbox.
func sh(ctx context.Context, script string) (string, error) {
	out, err := exec.CommandContext(ctx, "sh", "-c", script).CombinedOutput() //nolint:gosec // the test runs the script of the package

	return string(out), err
}

func TestPrograms_NamesEachProgramThatTheShellDoesNotFind(t *testing.T) {
	t.Parallel()

	needs := model.Needs{Programs: []string{"sh", absent, "o'dd;name"}}

	err := readiness.Programs(t.Context(), needs, `the build host "b"`, sh)

	require.ErrorIs(t, err, readiness.ErrMissing)
	require.ErrorContains(t, err, absent+`, o'dd;name not on the PATH of the gate on the build host "b"`)
	require.ErrorContains(t, err, "needs.programs or needs.setup")
}

func TestPrograms_NoTextOfTheSetupChangesTheResult(t *testing.T) {
	t.Parallel()

	for name, setup := range map[string]string{
		"no line end":            "printf 'using tools '; ",
		"no line end on stderr":  "printf 'using tools ' >&2; ",
		"an old mark":            "echo beehest-checked; echo 'beehest-missing sh'; ",
		"a mark with no line":    "printf 'beehest-'; ",
		"a trace of the script":  "set -x; ",
		"the text of the script": "set -v; ",
		"text after the marks":   "trap 'printf beehest-checked' EXIT; ",
		"a comment at its end":   "true # ready",
	} {
		require.NoError(t, readiness.Programs(t.Context(), model.Needs{Programs: []string{"sh"}, Setup: setup}, "p", sh), name)

		err := readiness.Programs(t.Context(), model.Needs{Programs: []string{absent, "sh", absent + "-2"}, Setup: setup}, "p", sh)

		require.ErrorIs(t, err, readiness.ErrMissing, name)
		require.ErrorContains(t, err, ": "+absent+", "+absent+"-2 not on", name)
	}
}

func TestPrograms_EachScriptHasAMarkOfItsOwn(t *testing.T) {
	t.Parallel()

	var scripts []string

	for range 2 {
		require.ErrorIs(t, readiness.Programs(t.Context(), model.Needs{Programs: []string{"sh"}}, "p", printing(&scripts, "")), readiness.ErrNotChecked)
	}

	assert.NotEqual(t, scripts[0], scripts[1], "the setup cannot know the mark")
}

func TestPrograms_PassesWhenTheSetupOfTheProjectPutsTheProgramOnThePath(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, "beehest-tool"), "#!/bin/sh\n"))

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
		err := readiness.Programs(t.Context(), model.Needs{Programs: []string{"sh"}, Setup: "exit 0; "}, "p", run)

		require.ErrorIs(t, err, readiness.ErrNotChecked, name)
		require.NotErrorIs(t, err, readiness.ErrMissing, name)
	}
}

func TestGit_StartsGitByNameAloneAndAtTheStartOfAPipe(t *testing.T) {
	t.Parallel()

	var scripts []string

	require.NoError(t, readiness.Git(t.Context(), "/a b/git", printing(&scripts, "\ngit version 2.50.0\n")))
	assert.Equal(t, []string{"echo; git --version", "echo; git --version | head -n 1"}, scripts)
}

func TestGit_AClosedGitThatDoesNotStartOneWayStopsTheRunAndAnOpenOneIsInDoubt(t *testing.T) {
	t.Parallel()

	const newer, older = "\ngit version 2.50.0\n", "\ngit version 2.36.1\n"

	for name, out := range map[string][]string{
		"no git starts":           {"sh: git: Permission denied\n", "sh: git: Permission denied\n"},
		"no git starts in a pipe": {older, "zsh: operation not permitted: git\n"},
		"a pipe starts another":   {newer, older},
	} {
		var scripts []string

		err := readiness.Git(t.Context(), "/w/bin/git", printing(&scripts, append(out, "\nbeehest-closed\n")...))

		require.ErrorIs(t, err, readiness.ErrSandboxGit, name)
		require.ErrorContains(t, err, "Add /w/bin to sandbox_read", name)
		assert.True(t, readiness.Finding{Err: err}.Stops(), name)

		scripts = nil
		err = readiness.Git(t.Context(), "/w/bin/git", printing(&scripts, append(out, "\n")...))

		require.ErrorIs(t, err, readiness.ErrGitDoubt, name)
		require.NotContains(t, err.Error(), "sandbox_read", "the folder is open already")
		assert.False(t, readiness.Finding{Err: err}.Stops(), name)
	}
}

func TestGit_ReadsWhetherTheFirstGitIsClosedWithARealShell(t *testing.T) {
	t.Parallel()

	// The PATH of the shell has no git, so each start by name fails, and the answer is the one about the path.
	noGit := func(ctx context.Context, script string) (string, error) { return sh(ctx, "PATH=/nowhere; "+script) }
	open := filepath.Join(t.TempDir(), "o'pen git")
	require.NoError(t, os.WriteFile(open, nil, 0o600))

	require.ErrorIs(t, readiness.Git(t.Context(), open, ignoringExit(noGit)), readiness.ErrGitDoubt)
	require.ErrorIs(t, readiness.Git(t.Context(), open+"-absent", ignoringExit(noGit)), readiness.ErrSandboxGit)
}

// ignoringExit is run with no error for a script that exits with a code.
func ignoringExit(run readiness.Shell) readiness.Shell {
	return func(ctx context.Context, script string) (string, error) {
		out, err := run(ctx, script)

		var exit *exec.ExitError
		if errors.As(err, &exit) {
			err = nil
		}

		return out, err
	}
}

func TestGit_ASandboxThatDoesNotStartIsNoPass(t *testing.T) {
	t.Parallel()

	for name, started := range map[string]int{"at the first script": 0, "at the read of the path": 2} {
		calls := 0
		err := readiness.Git(t.Context(), "/g", func(context.Context, string) (string, error) {
			calls++
			if calls > started {
				return "", errors.New("no sandbox starts")
			}

			return "sh: git: Permission denied\n", nil
		})

		require.ErrorIs(t, err, readiness.ErrNotChecked, name)
		require.ErrorContains(t, err, "no sandbox starts", name)
		assert.False(t, readiness.Finding{Err: err}.Stops(), name)
		assert.True(t, strings.HasPrefix(err.Error(), "not checked"), name)
	}
}
