package worktree_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

func TestCloneLock_HoldRunsFnWithTheCloneOfTheProjectAndReleasesTheLock(t *testing.T) {
	t.Parallel()

	repos := filepath.Join(t.TempDir(), "repos")
	lock := worktree.CloneLock{Repos: repos}

	var clone string

	require.NoError(t, lock.Hold(t.Context(), "my_project", func(got string) error {
		clone = got

		return nil
	}))

	assert.Equal(t, filepath.Join(repos, model.SafeName("my_project")), clone)
	assert.FileExists(t, clone+".lock")

	short, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	require.NoError(t, lock.Hold(short, "my_project", func(string) error { return nil }), "the lock of the first call is released")
}

func TestCloneLock_HoldReturnsTheErrorOfFnAndReleasesTheLock(t *testing.T) {
	t.Parallel()

	lock := worktree.CloneLock{Repos: t.TempDir()}

	err := lock.Hold(t.Context(), "p", func(string) error { return errNoLane })

	require.ErrorIs(t, err, errNoLane)
	require.NoError(t, lock.Hold(t.Context(), "p", func(string) error { return nil }))
}

func TestCloneLock_HoldWaitsForTheLockUntilTheContextEnds(t *testing.T) {
	t.Parallel()

	lock := worktree.CloneLock{Repos: t.TempDir()}

	require.NoError(t, lock.Hold(t.Context(), "p", func(string) error {
		short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()

		err := lock.Hold(short, "p", func(string) error {
			t.Error("a second holder ran while the lock was held")

			return nil
		})

		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorContains(t, err, "lock the clone of project p")

		return nil
	}))
}

func TestCloneLock_HoldIsAnErrorWhenTheFolderOfTheClonesCannotBeMade(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	err := worktree.CloneLock{Repos: filepath.Join(file, "repos")}.Hold(t.Context(), "p", func(string) error {
		t.Error("fn ran with no folder")

		return nil
	})

	require.ErrorContains(t, err, "make the folder for the clone of project p")
}

func TestCloneLock_OfRunsFnUnderTheLockOfTheProject(t *testing.T) {
	t.Parallel()

	lock := worktree.CloneLock{Repos: t.TempDir()}
	ran := false

	require.NoError(t, lock.Of("p")(t.Context(), func() error {
		ran = true

		short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()

		require.Error(t, lock.Hold(short, "p", func(string) error { return nil }), "the lock is held while fn runs")

		return nil
	}))

	assert.True(t, ran)
	require.ErrorIs(t, lock.Of("p")(t.Context(), func() error { return errNoLane }), errNoLane)
}
