package flow

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// markedGit is a git runner that notes the arguments of each call, apart for the calls that are marked as a read and the others.
type markedGit struct {
	runner        proc.Runner
	reads, others *[][]string
}

func (m markedGit) Run(ctx context.Context, args []string) model.CommandResult {
	list := m.others
	if proc.ReadOnly(ctx) {
		list = m.reads
	}

	*list = append(*list, args)

	return m.runner.Run(ctx, args)
}

// gitTrees is trees that give one git runner for every folder.
type gitTrees struct {
	trees

	git proc.Runner
}

func (g gitTrees) Git(string) proc.Runner { return g.git }

// callsWith returns how many of the calls hold the word.
func callsWith(calls [][]string, word string) int {
	return len(slices.DeleteFunc(slices.Clone(calls), func(args []string) bool { return !slices.Contains(args, word) }))
}

func TestGitRead_AnAgentStepMarksEachReadOfTheItemFolderAndNoCallThatWrites(t *testing.T) {
	t.Parallel()

	var reads, others [][]string

	a, outputs := trackedDirty(t)
	a.git = markedGit{runner: a.git, reads: &reads, others: &others}

	_, err := a.writeStartMark(t.Context())
	require.NoError(t, err)

	a.start, err = takeMark(t.Context(), a.git)
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(filepath.Join(a.dir, "a.txt"), []byte("one"), 0o600))

	_, err = a.commitStep(t.Context(), outputs)
	require.NoError(t, err)

	_, err = a.uncommitted(t.Context())
	require.NoError(t, err)

	_, err = a.earlierCommit(t.Context(), a.startHead, "fix(a): add a file")
	require.NoError(t, err)

	_, err = rewroteHistory(t.Context(), a.git, a.startHead, "HEAD")
	require.NoError(t, err)

	_, err = changed(t.Context(), a.git, a.start)
	require.NoError(t, err)

	_, err = a.trailerProblem(t.Context(), "fix(a): add a file", "One line.")
	require.NoError(t, err)

	for _, word := range []string{"rev-parse", "ls-files", "diff", "hash-object", "status", "interpret-trailers", "log", "merge-base"} {
		assert.Positive(t, callsWith(reads, word), "git %s only reads", word)
		assert.Zero(t, callsWith(others, word), "git %s only reads", word)
	}

	// The start mark and the commit each move the mark of the last head that the engine wrote, and the start mark moves the mark of the call.
	for word, calls := range map[string]int{"update-ref": 3, "add": 1, "commit": 1} {
		assert.Zero(t, callsWith(reads, word), "git %s writes, so it is never repeated", word)
		assert.Equal(t, calls, callsWith(others, word), "git %s", word)
	}

	assert.Len(t, others, 5, "no other call is left without the mark")
}

func TestGitRead_AReleaseMarksItsReadsAndNotTheRemovalOfTheWorktree(t *testing.T) {
	t.Parallel()

	var reads, others [][]string

	dir, head := gitTree(t)
	git := markedGit{runner: engineGit(dir), reads: &reads, others: &others}
	heads := func(context.Context) (string, error) { return head + "\trefs/heads/main\n", nil }
	free := func() (string, error) { return "", nil }

	ctx, cancel := context.WithTimeout(t.Context(), soonBound)
	defer cancel()

	reason, err := tryRemove(ctx, gitTrees{git: git}, dir, heads, free)
	require.NoError(t, err)
	assert.Contains(t, reason, "remove the worktree", "git refuses to remove the main worktree")

	assert.Len(t, reads, 3)
	assert.Equal(t, [][]string{{"worktree", "remove", dir}}, others)
}
