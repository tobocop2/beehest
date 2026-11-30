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
)

func TestAgents_AReviewCheckoutWaitsWhileAnotherHolderHasTheLockOfTheCloneOfAgentsThatTheProgramBuilds(t *testing.T) {
	t.Parallel()

	state := t.TempDir()
	work := filepath.Join(reposFolder(state), "p")
	require.NoError(t, os.MkdirAll(work, 0o700))
	runGit(t, work, "init", "-q")
	commitIn(t, work, "start")

	built := newAgents(config.Config{Projects: repositoryProject()}, flow.Options{StateDir: state}, treeAt(work), newAdapters(nil, nil, nil), nil)
	built.checkouts = filepath.Join(t.TempDir(), "checkouts")

	req := request()
	req.NoEdits = true

	held, release := make(chan struct{}), make(chan struct{})
	holder := make(chan error, 1)

	go func() {
		holder <- cloneLock{repos: reposFolder(state)}.hold(context.WithoutCancel(t.Context()), "p", func(string) error {
			close(held)
			<-release

			return nil
		})
	}()

	<-held

	type checkout struct {
		folder  string
		discard func()
		err     error
	}

	finished := make(chan checkout, 1)

	go func() {
		folder, discard, err := reviewsOf(built).Checkout(t.Context(), reviewCheckoutOf(req), work)
		finished <- checkout{folder, discard, err}
	}()

	select {
	case <-finished:
		close(release)
		t.Fatal("the review checkout ran while the test held the lock of the clone of the project")
	case <-time.After(500 * time.Millisecond):
	}

	assert.Len(t, worktreesOf(t, work), 1, "the review checkout added a record to the clone while the lock was held")

	close(release)
	require.NoError(t, <-holder)

	got := <-finished
	require.NoError(t, got.err)

	defer got.discard()

	assert.NotEqual(t, work, got.folder, "the checkout of the review is a copy, not the folder of the item")
}
