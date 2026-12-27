package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/proc"
)

func TestPrograms_ARequestForAnEmptyFolderRunsThereAndNotInTheWorktreeOfTheItem(t *testing.T) {
	t.Parallel()

	tree := t.TempDir()
	runs := engineCommands{run: program.Programs{Trees: treeAt(tree), Exec: func(spec proc.ExecRunner) proc.Runner { return spec }}}

	got, err := runs.Run(t.Context(), flow.CommandRequest{Project: "p", Item: "1", Run: []string{"pwd"}, Timeout: time.Minute, EmptyFolder: true})
	require.NoError(t, err)

	folder := strings.TrimSpace(got.Stdout)
	assert.Contains(t, filepath.Base(folder), "beehest-command-", "the program ran in a new folder made for it")
	assert.NotEqual(t, tree, folder)
	assert.NoDirExists(t, folder, "the folder is removed when the program ends")
}

func TestPrograms_ARequestForAnEmptyFolderNeedsNoWorktreeOrDiskCheck(t *testing.T) {
	t.Parallel()

	runs := engineCommands{run: program.Programs{Exec: func(spec proc.ExecRunner) proc.Runner { return spec }}}

	got, err := runs.Run(t.Context(), flow.CommandRequest{Project: "p", Item: "1", Run: []string{"ls", "-A"}, Timeout: time.Minute, EmptyFolder: true})
	require.NoError(t, err)
	assert.Empty(t, got.Stdout, "the folder holds no file")
	assert.Zero(t, got.RC)
}

func TestPrograms_AProgramThatHangsIsStoppedAtTheTimeoutOfTheRequest(t *testing.T) {
	t.Parallel()

	runs := engineCommands{run: program.Programs{Exec: func(spec proc.ExecRunner) proc.Runner { return spec }}}
	started := time.Now()

	got, err := runs.Run(t.Context(), flow.CommandRequest{Project: "p", Item: "1", Run: []string{"sleep", "60"}, Timeout: 300 * time.Millisecond, EmptyFolder: true})
	require.NoError(t, err)

	assert.Equal(t, 124, got.RC, "the runner reports its timeout as exit code 124")
	assert.Less(t, time.Since(started), 30*time.Second, "the program did not run its 60 seconds")
}

func TestPrograms_AProgramThatPrintsMuchAndHangsKeepsTheEndOfItsOutputAndNoChild(t *testing.T) {
	t.Parallel()

	const limit = 1000

	pidFile := filepath.Join(t.TempDir(), "child")
	script := `sleep 60 & echo $! > "$1"; yes line | head -c 1000000 >&2; echo; echo "the end" >&2; wait`
	runs := engineCommands{run: program.Programs{Exec: func(spec proc.ExecRunner) proc.Runner { return spec }}}

	got, err := runs.Run(t.Context(), flow.CommandRequest{Project: "p", Item: "1", Run: []string{"sh", "-c", script, "sh", pidFile}, Timeout: 5 * time.Second, EmptyFolder: true, KeepEnd: limit})
	require.NoError(t, err)

	assert.Equal(t, 124, got.RC)
	assert.Less(t, len(got.Stderr), limit+200, "the end of the output, the line for the rest and the note of the timeout")
	assert.Contains(t, got.Stderr, "the end\n")

	text, err := os.ReadFile(filepath.Clean(pidFile))
	require.NoError(t, err)

	pid, err := strconv.Atoi(strings.TrimSpace(string(text)))
	require.NoError(t, err, "the program wrote the pid of its child")

	assert.Eventually(t, func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH }, 10*time.Second, 50*time.Millisecond, "the timeout stops the child too")
}

func TestPrograms_TheEmptyFolderIsRemovedWhenTheProgramFails(t *testing.T) {
	t.Parallel()

	runs := engineCommands{run: program.Programs{Exec: func(spec proc.ExecRunner) proc.Runner { return spec }}}

	got, err := runs.Run(t.Context(), flow.CommandRequest{Project: "p", Item: "1", Run: []string{"sh", "-c", "pwd -P; exit 1"}, Timeout: time.Minute, EmptyFolder: true})
	require.NoError(t, err)
	assert.Equal(t, 1, got.RC)

	folder := strings.TrimSpace(got.Stdout)
	require.Contains(t, folder, "beehest-command-", "the program printed the folder it ran in")
	assert.NoDirExists(t, folder, "a failed program leaves no folder")
}

func TestPrograms_TheEmptyFolderIsRemovedWhenTheRunStopsWhileTheProgramRuns(t *testing.T) {
	t.Parallel()

	ready := filepath.Join(t.TempDir(), "folder")

	got, folder := runUntilStarted(t, ready, `pwd -P > "$1"; exec sleep 60`)

	assert.NotZero(t, got.RC, "a stopped program does not exit 0")
	require.Contains(t, folder, "beehest-command-", "the program wrote the folder it ran in before the run stopped")
	assert.NoDirExists(t, folder, "a stopped program leaves no folder")
}

func TestPrograms_AProgramThatStartsAChildLeavesNoChildWhenTheRunStops(t *testing.T) {
	t.Parallel()

	ready := filepath.Join(t.TempDir(), "child")

	_, line := runUntilStarted(t, ready, `sleep 60 & echo $! > "$1"; wait`)

	pid, err := strconv.Atoi(line)
	require.NoError(t, err, "the program wrote the pid of its child")

	assert.Eventually(t, func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH }, 10*time.Second, 50*time.Millisecond, "the child of the program is stopped with it")
}

// finished is the end of one run of a program.
type finished struct {
	out flow.CommandOutput
	err error
}

// runUntilStarted runs the shell script with the path ready as its first argument. It waits until the script has written one full line to ready,
// then stops the run and returns the output and that line. The stop never comes before the script has started, so the test does not race the start of the program.
func runUntilStarted(t *testing.T, ready, script string) (flow.CommandOutput, string) {
	t.Helper()

	ctx, stop := context.WithCancel(t.Context())
	defer stop()

	done := make(chan finished, 1)

	go func() {
		runs := engineCommands{run: program.Programs{Exec: func(spec proc.ExecRunner) proc.Runner { return spec }}}
		out, err := runs.Run(ctx, flow.CommandRequest{Project: "p", Item: "1", Run: []string{"sh", "-c", script, "sh", ready}, Timeout: time.Minute, EmptyFolder: true})
		done <- finished{out, err}
	}()

	line := waitForLine(t, ready)

	stop()

	select {
	case end := <-done:
		require.NoError(t, end.err)

		return end.out, line
	case <-time.After(30 * time.Second):
		require.FailNow(t, "the run did not end after it was stopped")

		return flow.CommandOutput{}, ""
	}
}

// waitForLine returns the first line of the file at path once the file holds one full line.
func waitForLine(t *testing.T, path string) string {
	t.Helper()

	folder, err := os.OpenRoot(filepath.Dir(path))
	require.NoError(t, err)

	defer func() { require.NoError(t, folder.Close()) }()

	var line string

	require.Eventually(t, func() bool {
		data, err := folder.ReadFile(filepath.Base(path))
		if err != nil || !strings.HasSuffix(string(data), "\n") {
			return false
		}

		line = strings.TrimSpace(string(data))

		return true
	}, 30*time.Second, 20*time.Millisecond, "the program never wrote its line")

	return line
}
