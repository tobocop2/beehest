package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

func worktreeRecords(t *testing.T, dir string) int {
	t.Helper()

	entries, err := os.ReadDir(filepath.Join(dir, ".git", "worktrees"))
	if os.IsNotExist(err) {
		return 0
	}

	require.NoError(t, err)

	return len(entries)
}

func TestGateSandbox_ARunWaitsWhileTheLockOfTheCloneIsHeldAndThenTouchesTheClone(t *testing.T) { //nolint:paralleltest // ownTemp changes TMPDIR for the process
	ownTemp(t)

	repo := repoWithCommit(t)
	fake := &fakeEnforcer{}
	sb := cloneOf(sandboxFor(t, fake, nil), repo)

	held, release := make(chan struct{}), make(chan struct{})
	holder := make(chan error, 1)

	go func() {
		holder <- sb.Clones.Hold(context.WithoutCancel(t.Context()), "p", func(string) error {
			close(held)
			<-release

			return nil
		})
	}()

	<-held

	finished := make(chan int, 1)

	go func() {
		_, code := sb.Run(t.Context(), "p", repo, []string{"true"}, nil, 0)
		finished <- code
	}()

	select {
	case <-finished:
		close(release)
		t.Fatal("the gate ran while the test held the lock of the clone of the project")
	case <-time.After(500 * time.Millisecond):
	}

	assert.Zero(t, worktreeRecords(t, repo), "the gate added its copy to the clone while the lock was held")

	close(release)
	require.NoError(t, <-holder)
	require.Zero(t, <-finished)
	assert.NotEmpty(t, fake.dir, "the command ran once the lock was free")
}

func TestDepsOn_TheGateOfAProjectTakesTheLockOfTheCloneThatItsWorktreesTake(t *testing.T) {
	t.Parallel()

	deps := depsOn(config.Config{}, flow.Options{StateDir: t.TempDir()}, logins{}, newAdapters(nil, nil, nil))

	engine, ok := deps.Trees.(engineTrees)
	require.True(t, ok)
	trees := engine.worktrees

	stated, ok := deps.Gate.(gateWithState)
	require.True(t, ok)
	gates := stated.projectGate

	held, done := make(chan struct{}), make(chan struct{})
	finished := make(chan error, 1)

	go func() {
		finished <- worktree.CloneLock{Repos: trees.repos}.Hold(context.WithoutCancel(t.Context()), "p", func(string) error {
			close(held)
			<-done

			return nil
		})
	}()

	<-held

	bounded, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()

	err := gates.sandbox.Clones.Of("p")(bounded, func() error { return nil })

	close(done)
	require.NoError(t, <-finished)
	require.ErrorIs(t, err, context.DeadlineExceeded, "the gate took a lock that the worktrees of the project never hold")
}
