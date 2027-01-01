package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"syscall"
	"time"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox/gaterun"
)

// localDisk is the disk floor of a lane that starts on this machine. It measures the worktree root and the state folder, and the floor and the wait are the
// `host.disk_floor_gb` and `host.disk_wait_minutes` of the project: of the block of this machine when the project has one, else of the block of its build host.
// A project with no host block, and a localDisk with no free function, is not checked.
type localDisk struct {
	projects map[string]config.Project
	// root is the folder of the worktrees of the items. state is the state folder, which holds the store and the logs.
	root, state string
	// temp is the temporary folder of the jobs, or empty for none to check.
	temp string
	// sameDisk reports whether two folders are on one file system.
	sameDisk func(a, b string) bool
	free     host.FreeSpace
	poll     time.Duration
}

// newLocalDisk returns the disk floor of the lanes of the projects, which reads the free space with `df`.
func newLocalDisk(projects map[string]config.Project, stateDir string) localDisk {
	return localDisk{
		projects: projects,
		root:     filepath.Join(stateDir, "trees"), state: stateDir, temp: gaterun.TempDir(), sameDisk: sameDisk,
		free: host.DfFree(proc.NewExecRunner("df", "")),
		poll: defaultDiskPoll,
	}
}

// check refuses a start of a lane of the project when the worktree root, the state folder or the temporary folder is under the floor of the project,
// after the wait of the project. A refusal for the temporary folder alone wraps host.ErrTempLow.
func (d localDisk) check(ctx context.Context, project string) error {
	floor, ok := d.floor(project)
	if !ok {
		return nil
	}

	if err := floor.Check(ctx, d.root, d.state); err != nil {
		return err
	}

	return d.checkTemp(ctx, floor)
}

// tempFull is nil unless the temporary folder is on a file system of its own that is under the floor of the project. It does not wait.
// A read that fails is nil too, so a failed gate stays failed unless the folder is measured low.
func (d localDisk) tempFull(ctx context.Context, project string) error {
	floor, ok := d.floor(project)
	if !ok || d.temp == "" || d.sameDisk(d.temp, d.state) {
		return nil
	}

	floor.Wait = 0

	if err := d.checkTemp(ctx, floor); errors.Is(err, host.ErrDiskLow) {
		return err
	}

	return nil
}

// checkTemp is the check of floor for the temporary folder.
func (d localDisk) checkTemp(ctx context.Context, floor host.LocalFloor) error {
	if d.temp == "" {
		return nil
	}

	if err := floor.Check(ctx, d.temp); err != nil {
		return fmt.Errorf("%w. Free space there, or set TMPDIR to a folder on a larger file system: %w", host.ErrTempLow, err)
	}

	return nil
}

// floor is the disk floor of the project, and false for a project that is not checked.
func (d localDisk) floor(project string) (host.LocalFloor, bool) {
	found, ok := d.projects[project]
	block := cmp.Or(found.LocalBlock(), found.Host)

	if !ok || block == nil || d.free == nil {
		return host.LocalFloor{}, false
	}

	wait := time.Duration(block.DiskWaitMinutes) * time.Minute

	return host.LocalFloor{Free: d.free, FloorGB: block.DiskFloorGB, Wait: wait, Poll: d.poll}, true
}

// sameDisk reports whether the two folders are on one file system. A folder that cannot be read counts as on the same one, so nothing changes for it.
func sameDisk(a, b string) bool {
	first, firstOK := deviceOf(a)
	second, secondOK := deviceOf(b)

	return !firstOK || !secondOK || first == second
}

// deviceOf is the file system of the folder.
func deviceOf(dir string) (uint64, bool) {
	var stat syscall.Stat_t
	if err := syscall.Stat(dir, &stat); err != nil {
		return 0, false
	}

	return uint64(stat.Dev), true //nolint:gosec,unconvert,nolintlint // Dev is an int32 on macOS and a uint64 on Linux, and only equality is read
}
