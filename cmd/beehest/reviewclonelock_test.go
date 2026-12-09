package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

func TestAgents_AReviewCheckoutWaitsWhileAnotherHolderHasTheLockOfTheCloneOfAgentsThatTheProgramBuilds(t *testing.T) {
	t.Parallel()

	state := t.TempDir()
	work := filepath.Join(reposFolder(state), "p")
	require.NoError(t, os.MkdirAll(work, 0o700))
	runGit(t, work, "init", "-q")
	commitIn(t, work, "start")

	built := newAgents(config.Config{Projects: repositoryProject()}, flow.Options{StateDir: state}, outerSystem, treeAt(work), newAdapters(nil, nil, nil), nil)
	built.checkouts = filepath.Join(t.TempDir(), "checkouts")

	req := request()
	req.NoEdits = true

	reviews := reviewsOf(built)
	copied := filepath.Join(reviewFolder(t, reviews, req), "work")
	holds := noteHolds(&reviews, copied)

	held, release := make(chan struct{}), make(chan struct{})
	holder := make(chan error, 1)

	go func() {
		holder <- worktree.CloneLock{Repos: reposFolder(state)}.Hold(context.WithoutCancel(t.Context()), "p", func(string) error {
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
		folder, discard, err := reviews.Checkout(t.Context(), reviewCheckoutOf(req), work)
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

	// The lock of the clone is held when the old checkout is emptied, and then again when the worktree is added.
	holds.mu.Lock()
	defer holds.mu.Unlock()

	require.NotEmpty(t, holds.made, "the review checkout took no lock of the clone")
	assert.False(t, holds.made[0], "the first hold of the lock, which empties the old checkout, made the worktree")
	assert.Contains(t, holds.made, true, "no hold of the lock of the clone covered the worktree add")
}

// reviewFolder returns the folder of the checkout of the request under reviews.
func reviewFolder(t *testing.T, reviews worktree.Reviews, req flow.AgentRequest) string {
	t.Helper()

	folder, err := reviews.Folder(reviewCheckoutOf(req))
	require.NoError(t, err)

	return folder
}

// holdLog records, for each hold of the lock of the clone in order, whether the folder copied appeared during the hold.
type holdLog struct {
	mu   sync.Mutex
	made []bool
}

// noteHolds makes each hold of the clone lock of reviews note whether the folder copied appeared while it was held.
func noteHolds(reviews *worktree.Reviews, copied string) *holdLog {
	log := &holdLog{}
	inner := reviews.Source

	reviews.Source = func(project string) worktree.Source {
		source := inner(project)
		hold := source.Hold

		source.Hold = func(ctx context.Context, fn func() error) error {
			return hold(ctx, func() error {
				_, before := os.Lstat(copied)
				err := fn()
				_, after := os.Lstat(copied)

				log.mu.Lock()
				log.made = append(log.made, before != nil && after == nil)
				log.mu.Unlock()

				return err
			})
		}

		return source
	}

	return log
}
