package skypilot

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/lockfile"
)

// startLockRetry is the wait between two tries to take the lock of a start.
const startLockRetry = 25 * time.Millisecond

// WithStartLocks sets the folder of the start locks. Starts of one cluster name that share the folder run one at a time, so a start never reads the cluster of another start in progress as absent.
func WithStartLocks(dir string) Option { return func(h *Host) { h.startLocks = dir } }

// lockStart takes the lock of a start of the cluster and returns the function that frees it. A host with no lock folder takes no lock.
func (h *Host) lockStart(ctx context.Context) (func(), error) {
	if h.startLocks == "" {
		return func() {}, nil
	}

	if err := os.MkdirAll(h.startLocks, 0o700); err != nil {
		return nil, fmt.Errorf("lock the start of cluster %s: %w", h.cluster, err)
	}

	lock := lockfile.Open(filepath.Join(h.startLocks, h.cluster+".lock"))
	if _, err := lock.TryLockContext(ctx, startLockRetry); err != nil {
		return nil, fmt.Errorf("lock the start of cluster %s: %w", h.cluster, err)
	}

	return func() { _ = lock.Unlock() }, nil
}

// absent says that the provider lists no cluster of this name. A read that fails gives false: beehest does not delete what it cannot prove it made.
func (h *Host) absent(ctx context.Context) bool {
	remnants, err := h.Remaining(ctx)

	return err == nil && len(remnants) == 0
}

// discard deletes the cluster that a failed start made, and returns cause with what the delete left. A cancel of the run does not stop the delete.
// The caller reads the provider after a failed start and reports it, but reads nothing when the run is canceled, so discard reports that case.
func (h *Host) discard(ctx context.Context, cause error) error {
	clean := context.WithoutCancel(ctx)
	downErr := h.Down(clean)

	remnants, err := h.Remaining(clean)
	if err == nil && len(remnants) == 0 {
		return cause
	}

	if downErr != nil {
		cause = fmt.Errorf("%w: delete the cluster of the failed start: %w", cause, downErr)
	}

	switch {
	case ctx.Err() == nil:
		return cause
	case err != nil:
		return fmt.Errorf("%w: read the host after the delete: %w: %w", cause, err, host.ErrLeftBehind)
	}

	return fmt.Errorf("%w: SkyPilot still lists cluster %s after the delete: %w", cause, h.cluster, host.ErrLeftBehind)
}
