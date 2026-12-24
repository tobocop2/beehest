package skypilot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/lockfile"
)

// The wait between two tries to take the lock of a start, and the mode of the folder of the locks: only its owner uses it.
const (
	startLockRetry      = 25 * time.Millisecond
	startLockFolderMode = 0o700
)

// WithStartLocks sets the folder of the start locks. Starts that share the folder, of cluster names that can have one name on a cloud, run one at a time, so a start never reads the cluster of another start in progress as absent.
func WithStartLocks(dir string) Option { return func(h *Host) { h.startLocks = dir } }

// underStartLock runs start while it holds the lock of a start of the cluster. A host with no lock folder takes no lock.
func (h *Host) underStartLock(ctx context.Context, start func() error) (err error) {
	if h.startLocks == "" {
		return start()
	}

	if err = os.MkdirAll(h.startLocks, startLockFolderMode); err != nil {
		return fmt.Errorf("lock the start of cluster %s: %w", h.cluster, err)
	}

	lock := lockfile.Open(filepath.Join(h.startLocks, lockName(h.cluster)+".lock"))
	if _, err = lock.TryLockContext(ctx, startLockRetry); err != nil {
		return fmt.Errorf("lock the start of cluster %s: %w", h.cluster, err)
	}

	defer func() { err = errors.Join(err, lock.Unlock()) }()

	return start()
}

// launchOrDelete runs one start of the cluster, and deletes a cluster that a failed start made.
func (h *Host) launchOrDelete(ctx context.Context, args []string) error {
	isNew, err := h.claim(ctx)
	if err != nil {
		return err
	}

	if err = h.launch(ctx, args); err != nil && isNew {
		return h.discard(ctx, err)
	}

	return err
}

// claim reads the clusters of each user before a start. It refuses the start when another cluster has one name on a cloud with this one.
// It returns true when SkyPilot lists no cluster of this name. A read that fails gives false: beehest does not delete what it cannot prove it made.
func (h *Host) claim(ctx context.Context) (bool, error) {
	records, err := h.allClusters(ctx)
	isNew := err == nil

	for _, record := range records {
		switch name := *record.Name; {
		case name == h.cluster:
			isNew = false
		case sameCloudName(name, h.cluster):
			return false, fmt.Errorf("%w: SkyPilot has cluster %s, and a cloud gives it and %s one name, so this start takes its machine. Give `build_host` another name", ErrConfig, name, h.cluster)
		}
	}

	return isNew, nil
}

// allClusters runs `sky status -r -o json -u`: the clusters that SkyPilot records on this machine, of each user.
func (h *Host) allClusters(ctx context.Context) ([]clusterRecord, error) {
	out, err := link.Run(ctx, h.sky, "sky status", []string{"status", "-r", "-o", jsonFormat, "-u"})
	if err != nil {
		return nil, err
	}

	return decodeClusters(out)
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
