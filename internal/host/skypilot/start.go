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

// WithStartLocks sets the folder of the start locks. Starts that share the folder, of one cluster name in the form of a cloud, run one at a time, so a start never reads the cluster of another start in progress as absent.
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
// A list that is not read gives no delete: beehest does not delete what it cannot prove it made.
func (h *Host) launchOrDelete(ctx context.Context, args []string) error {
	records, unread := h.allClusters(ctx)

	listed, err := h.claim(records)
	if err != nil {
		return err
	}

	err = h.launch(ctx, args)

	switch {
	case err == nil || listed:
		return err
	case unread != nil:
		return fmt.Errorf("%w: the list of clusters was not read before the start, so nothing is deleted and a host can be left: %w", err, unread)
	}

	return h.discard(ctx, err)
}

// claim says that SkyPilot lists a cluster of this name. It refuses the start when another cluster has one name on a cloud with this one.
func (h *Host) claim(records []clusterRecord) (bool, error) {
	listed := false

	for _, record := range records {
		switch name := *record.Name; {
		case name == h.cluster:
			listed = true
		case sameCloudName(name, h.cluster):
			return false, fmt.Errorf("%w: SkyPilot has cluster %s, and a cloud gives it and %s one name, so this start can take its machine. Give `build_host` another name. If cluster %s is gone, run `sky status -r` and start again", ErrConfig, name, h.cluster, name)
		}
	}

	return listed, nil
}

// allClusters runs `sky status -o json -u`: the clusters that SkyPilot records on this machine, of each user.
// With `-r`, SkyPilot writes a note on each cluster that it refreshes before the list, and the list is then not readable.
func (h *Host) allClusters(ctx context.Context) ([]clusterRecord, error) {
	out, err := link.Run(ctx, h.sky, "sky status", []string{"status", "-o", jsonFormat, "-u"})
	if err != nil {
		return nil, err
	}

	return decodeClusters(out)
}

// mayDelete reads the clusters again before a delete. Two long names that a cloud cuts to one name have two start locks, so the other one can have its machine by now.
func (h *Host) mayDelete(ctx context.Context) error {
	records, err := h.allClusters(ctx)
	if err != nil {
		return err
	}

	_, err = h.claim(records)

	return err
}

// keptHost returns cause when the start deletes nothing. A canceled run reads nothing after it, so the error says that a host is left.
func keptHost(ctx context.Context, cause, unsure error) error {
	cause = fmt.Errorf("%w: nothing is deleted and a host can be left: %w", cause, unsure)
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %w", cause, host.ErrLeftBehind)
	}

	return cause
}

// discard deletes the cluster that a failed start made, and returns cause with what the delete left. A cancel of the run does not stop the delete.
// The caller reads the provider after a failed start and reports it, but reads nothing when the run is canceled, so discard reports that case.
func (h *Host) discard(ctx context.Context, cause error) error {
	clean := context.WithoutCancel(ctx)
	if err := h.mayDelete(clean); err != nil {
		return keptHost(ctx, cause, err)
	}

	downErr := h.Down(clean)

	remnants, err := h.Remaining(clean)
	if err == nil && len(remnants) == 0 {
		return cause
	}

	return h.leftAfterDelete(ctx, cause, downErr, err)
}

// leftAfterDelete returns cause with a delete that did not show the cluster gone. readErr is the failure of the read after the delete.
func (h *Host) leftAfterDelete(ctx context.Context, cause, downErr, readErr error) error {
	if downErr != nil {
		cause = fmt.Errorf("%w: delete the cluster of the failed start: %w", cause, downErr)
	}

	switch {
	case ctx.Err() == nil:
		return cause
	case readErr != nil:
		return fmt.Errorf("%w: read the host after the delete: %w: %w", cause, readErr, host.ErrLeftBehind)
	}

	return fmt.Errorf("%w: SkyPilot still lists cluster %s after the delete: %w", cause, h.cluster, host.ErrLeftBehind)
}
