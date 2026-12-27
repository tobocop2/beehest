package proc_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
)

func TestLookPath_SkipsAFileThatThisUserCannotExecute(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root can execute a file with any execute bit")
	}

	first, second := t.TempDir(), t.TempDir()

	for _, dir := range []string{first, second} {
		require.NoError(t, exectest.Write(filepath.Join(dir, "gh"), "#!/bin/sh\n"))
	}

	// The owner has no execute bit and every other user has one.
	require.NoError(t, exectest.ChmodProgram(filepath.Join(first, "gh"), 0o601))

	found, err := proc.LookPath("gh", first+string(os.PathListSeparator)+second)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(second, "gh"), found)

	_, err = proc.LookPath("gh", first)
	require.ErrorIs(t, err, exec.ErrNotFound)
}

func TestExecRunner_KeepsTheFirstBytesOfEachStreamAndNoMore(t *testing.T) {
	t.Parallel()

	runner := proc.NewExecRunner("/bin/sh", "")
	runner.KeepBytes = 4

	done := runner.Run(t.Context(), []string{"-c", "printf abcdefgh; printf ij >&2; printf klmnop >&2"})

	require.Equal(t, 0, done.ExitCode)
	require.Equal(t, "abcd", done.Stdout)
	require.Equal(t, "ijkl", done.Stderr)
}

func TestExecRunner_KeepEndHoldsTheLastLinesOfEachStreamAndTheNoteOfTheRunner(t *testing.T) {
	t.Parallel()

	runner := proc.NewExecRunner("/bin/sh", "")
	runner.KeepEnd = 8

	const dropped = "[the start of the output is dropped: it is longer than the limit]\n"

	done := runner.Run(t.Context(), []string{"-c", "printf 'first\\nlast\\n'; printf 'one\\ntwo\\nthree' >&2; exit 3"})

	require.Equal(t, 3, done.ExitCode)
	require.Equal(t, dropped+"last\n", done.Stdout)
	require.Equal(t, dropped+"three", done.Stderr)

	runner.Timeout = 2 * time.Second
	done = runner.Run(t.Context(), []string{"-c", "echo 'a long line' >&2; exec sleep 60"})

	require.True(t, done.TimedOut)
	require.Equal(t, dropped+"/bin/sh: timed out", done.Stderr, "the note is not a part of the limit")
}
