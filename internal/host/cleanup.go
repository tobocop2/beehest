package host

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/tobocop2/beehest/internal/model"
)

// cleanupRunner is the cleanup that a provider adds to the contract: it runs the cleanup command of the project and waits for its end. A host with no command gives the empty state.
type cleanupRunner interface {
	Cleanup(ctx context.Context) (model.Cleanup, error)
}

// cleanupStarter is the start of the same command with no wait.
type cleanupStarter interface {
	StartCleanup(ctx context.Context) error
}

// StartCleanup starts the cleanup command of the host and does not wait for it. A provider that has none starts nothing.
func StartCleanup(ctx context.Context, h Host) error {
	starter, ok := h.(cleanupStarter)
	if !ok {
		return nil
	}

	return starter.StartCleanup(ctx)
}

// StartCleanup starts the cleanup of the wrapped provider.
func (f floored) StartCleanup(ctx context.Context) error { return StartCleanup(ctx, f.Host) }

// checkSpace runs DiskFloor. When the host is under its floor and has a cleanup command, it runs the command and then DiskFloor again.
// The refusal of a host that is still under its floor says what the command did.
func (f floored) checkSpace(ctx context.Context) error {
	low := DiskFloor(ctx, f.Host, f.floorGB)

	runner, ok := f.Host.(cleanupRunner)
	if !ok || !errors.Is(low, ErrDiskLow) {
		return low
	}

	run, err := runner.Cleanup(ctx)
	if err == nil && run.State == "" {
		return low
	}

	if ctx.Err() != nil {
		return ctx.Err() //nolint:wrapcheck // the cancel of the caller is the error
	}

	return afterCleanup(DiskFloor(ctx, f.Host, f.floorGB), run, err)
}

// afterCleanup adds to the refusal of a host that is still under its floor what the run did, or why it has no result.
func afterCleanup(low error, run model.Cleanup, err error) error {
	switch {
	case !errors.Is(low, ErrDiskLow):
		return low
	case err != nil:
		return fmt.Errorf("%w. host.cleanup_command did not run to its end: %w", low, err)
	default:
		return fmt.Errorf("%w. host.cleanup_command %s", low, outcomeOf(run))
	}
}

// outcomeOf says what a run did that left the host under its floor.
func outcomeOf(run model.Cleanup) string {
	const readLog = ". Read .beehest/cleanup.log on the host"

	switch run.State {
	case model.CleanupBusy:
		return "did not run, because a job still runs on the host. Set disk_wait_minutes to wait for it"
	case model.CleanupDrained:
		return "did not run, because the host is drained"
	case model.CleanupEnded:
		return fmt.Sprintf("ended with exit %d and did not free enough", run.Exit) + readLog
	case model.CleanupUnrecorded:
		return "has no result on record. The disk or the runtime folder of the host user takes no write, or the host restarted or changed its clock"
	case model.CleanupRunning, model.CleanupStopped, model.CleanupUnreadable:
	}

	return "was stopped before its end, after 10 minutes at the latest" + readLog
}

// DiskLow says why a host under its disk floor stays closed. Command is false when the project sets no cleanup command.
// Cleanup is the state of the command: running, waiting for the jobs of the host, ended or stopped. It is empty when the host has no record of a run.
// TempFolder is set when the file system of the temporary folder is under the floor: it is its mount point, and TempFreeBytes is its free space.
// NoInodes and TempNoInodes are true for the file system of the work folder or of the temporary folder with no free inode, which is a reason to stay
// closed whatever its free space.
// Recent is false for a run that is so long ago that the next job starts another one. ClockBack is true for a run that is dated after the clock of the host.
type DiskLow struct {
	FloorGB   int                `json:"floor_gb"`
	Command   bool               `json:"cleanup_command"`
	Cleanup   model.CleanupState `json:"cleanup,omitempty"`
	Recent    bool               `json:"recent,omitempty"`
	Started   *time.Time         `json:"started,omitempty"`
	Ended     *time.Time         `json:"ended,omitempty"`
	Exit      *int               `json:"exit,omitempty"`
	ClockBack bool               `json:"clock_went_back,omitempty"`

	TempFolder    string  `json:"temp_folder,omitempty"`
	TempFreeBytes *uint64 `json:"temp_free_bytes,omitempty"`

	NoInodes     bool `json:"no_inodes,omitempty"`
	TempNoInodes bool `json:"temp_no_inodes,omitempty"`
}

// diskLowOf is the floor of the host and the last run of its cleanup, and nil for a host that has its floor.
func diskLowOf(in VerdictInput, declared Declared) *DiskLow {
	if !in.diskLow() {
		return nil
	}

	low := &DiskLow{FloorGB: declared.FloorGB, Command: declared.Cleanup, NoInodes: in.Load.Disk.NoInodes, TempNoInodes: in.Load.Disk.TempNoInodes}
	if disk := in.Load.Disk; tempBelowFloor(disk, declared.FloorGB) != nil {
		low.TempFolder, low.TempFreeBytes = disk.TempFolder, &disk.TempFreeBytes
	}

	if declared.Cleanup {
		low.setRun(in.Load)
	}

	return low
}

// setRun sets what the command does or did. While a job holds a slot, the command waits.
func (low *DiskLow) setRun(load model.HostLoad) {
	run := load.Cleanup
	if run.State != model.CleanupRunning && len(load.Held) > 0 {
		low.Cleanup = model.CleanupBusy

		return
	}

	low.Cleanup, low.Recent, low.Started, low.Ended = run.State, run.Recent, knownTime(run.Started), knownTime(run.Ended)
	low.ClockBack = run.Ahead

	if run.State == model.CleanupEnded {
		low.Exit = &run.Exit
	}
}

// knownTime is a pointer to the time, or nil for the zero time.
func knownTime(at time.Time) *time.Time {
	if at.IsZero() {
		return nil
	}

	return &at
}
