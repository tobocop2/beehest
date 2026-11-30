package main

import (
	"path/filepath"
	"strings"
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
