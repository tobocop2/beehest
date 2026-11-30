package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tobocop2/beehest/internal/lockfile"
	"github.com/tobocop2/beehest/internal/model"
)

// lockRetry is how often a start that waits for the lock of a clone tries it again.
const lockRetry = 25 * time.Millisecond

// CloneLock is the file lock of the clone of each project under the folder Repos. Every git worktree command on a clone runs under it, so no two of them
// race. A file lock also holds across engines that share the repos folder.
type CloneLock struct{ Repos string }

// Hold runs fn while it holds the lock of the clone of the project.
func (l CloneLock) Hold(ctx context.Context, project string, fn func(clone string) error) (err error) {
	if err = os.MkdirAll(l.Repos, ownerOnly); err != nil {
		return fmt.Errorf("make the folder for the clone of project %s: %w", project, err)
	}

	clone := filepath.Join(l.Repos, model.SafeName(project))

	held := lockfile.Open(clone + ".lock")
	if _, err = held.TryLockContext(ctx, lockRetry); err != nil {
		return fmt.Errorf("lock the clone of project %s: %w", project, err)
	}

	defer func() { err = errors.Join(err, held.Unlock()) }()

	return fn(clone)
}

// Of returns the lock of the clone of the project as a function that runs fn under it.
func (l CloneLock) Of(project string) func(ctx context.Context, fn func() error) error {
	return func(ctx context.Context, fn func() error) error {
		return l.Hold(ctx, project, func(string) error { return fn() })
	}
}
