package main

import (
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/proc"
)

func TestPrograms_ARequestForAnEmptyFolderRunsThereAndNotInTheWorktreeOfTheItem(t *testing.T) {
	t.Parallel()

	tree := t.TempDir()
	runs := programs{trees: treeAt(tree), exec: func(spec proc.ExecRunner) proc.Runner { return spec }}

	got, err := runs.Run(t.Context(), flow.CommandRequest{Project: "p", Item: "1", Run: []string{"pwd"}, Timeout: time.Minute, EmptyFolder: true})
	require.NoError(t, err)

	folder := strings.TrimSpace(got.Stdout)
	assert.Contains(t, filepath.Base(folder), "beehest-command-", "the program ran in a new folder made for it")
	assert.NotEqual(t, tree, folder)
	assert.NoDirExists(t, folder, "the folder is removed when the program ends")
}

func TestPrograms_ARequestForAnEmptyFolderNeedsNoWorktreeOrDiskCheck(t *testing.T) {
	t.Parallel()

	runs := programs{exec: func(spec proc.ExecRunner) proc.Runner { return spec }}

	got, err := runs.Run(t.Context(), flow.CommandRequest{Project: "p", Item: "1", Run: []string{"ls", "-A"}, Timeout: time.Minute, EmptyFolder: true})
	require.NoError(t, err)
	assert.Empty(t, got.Stdout, "the folder holds no file")
	assert.Zero(t, got.RC)
}

func TestPrograms_AProgramThatHangsIsStoppedAtTheTimeoutOfTheRequest(t *testing.T) {
	t.Parallel()

	runs := programs{exec: func(spec proc.ExecRunner) proc.Runner { return spec }}
	started := time.Now()

	got, err := runs.Run(t.Context(), flow.CommandRequest{Project: "p", Item: "1", Run: []string{"sleep", "60"}, Timeout: 300 * time.Millisecond, EmptyFolder: true})
	require.NoError(t, err)

	assert.Equal(t, 124, got.RC, "the runner reports its timeout as exit code 124")
	assert.Less(t, time.Since(started), 30*time.Second, "the program did not run its 60 seconds")
}

func TestPrograms_TheEmptyFolderIsRemovedWhenTheProgramFailsOrHangs(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		script  string
		limit   time.Duration
		wantRC  int
		message string
	}{
		"the_program_exits_non_zero": {"pwd -P; exit 1", time.Minute, 1, "a failed program leaves no folder"},

		"the_program_hangs_past_the_limit": {"pwd -P; sleep 60", 500 * time.Millisecond, 124, "a stopped program leaves no folder"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			runs := programs{exec: func(spec proc.ExecRunner) proc.Runner { return spec }}

			got, err := runs.Run(t.Context(), flow.CommandRequest{Project: "p", Item: "1", Run: []string{"sh", "-c", test.script}, Timeout: test.limit, EmptyFolder: true})
			require.NoError(t, err)
			assert.Equal(t, test.wantRC, got.RC)

			folder := strings.TrimSpace(got.Stdout)
			require.Contains(t, folder, "beehest-command-", "the program printed the folder it ran in")
			assert.NoDirExists(t, folder, test.message)
		})
	}
}

func TestPrograms_AProgramThatStartsAChildLeavesNoChildAfterTheLimit(t *testing.T) {
	t.Parallel()

	runs := programs{exec: func(spec proc.ExecRunner) proc.Runner { return spec }}

	got, err := runs.Run(t.Context(), flow.CommandRequest{Project: "p", Item: "1", Run: []string{"sh", "-c", "sleep 60 & echo $!; wait"}, Timeout: 500 * time.Millisecond, EmptyFolder: true})
	require.NoError(t, err)
	assert.Equal(t, 124, got.RC)

	pid, err := strconv.Atoi(strings.TrimSpace(got.Stdout))
	require.NoError(t, err, "the program printed the pid of its child")

	assert.Eventually(t, func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH }, 10*time.Second, 50*time.Millisecond, "the child of the program is stopped with it")
}
