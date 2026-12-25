package bubblewrap

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/sandbox"
)

// allOpen returns the options for a plan on a machine where each write path exists: an open null device takes the place of each one, in path order.
func allOpen(t *testing.T, plan sandbox.Plan) []string {
	t.Helper()

	var files []*os.File

	found := binds(plan)
	for _, path := range slices.Sorted(maps.Keys(found)) {
		if !found[path] {
			continue
		}

		fd, err := syscall.Open(os.DevNull, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
		require.NoError(t, err)

		file := os.NewFile(uintptr(fd), path)
		t.Cleanup(func() { require.NoError(t, file.Close()) })

		files = append(files, file)
	}

	return argsFor(plan, nil, nil, files)
}

func TestRun_AReadPathInAWritePathIsWritableAndAWritePathInAReadPathStaysWritable(t *testing.T) {
	t.Parallel()

	plan := sandbox.Plan{
		Read:  []string{"/tmp/w/deep/r", "/tmp/w", "/tmp/wide", "/tmp/o", "/tmp/o/w/r"},
		Write: []string{"/tmp/w", "/tmp/o/w"},
	}

	assert.Equal(t, append(newMounts(nil),
		"--ro-bind-try", "/tmp/o", "/tmp/o",
		"--bind-fd", "3", "/tmp/o/w",
		"--bind-fd", "4", "/tmp/w",
		"--ro-bind-try", "/tmp/wide", "/tmp/wide",
	), allOpen(t, plan), "a read bind after the write bind around it would close that part of the write path")
}

func TestRun_TheRootIsReadOnlyAndTheWritePathsAndTheReadPathsInTmpOutsideThemAreBoundInPathOrder(t *testing.T) {
	t.Parallel()

	plan := sandbox.Plan{
		Read:  []string{"/usr", "/home/o/state/trees/p/1", "/tmp/review/work", "/tmp/b1/run/login/", "/tmpfiles/x"},
		Write: []string{"/dev/null", "/dev/tty", "/proc/self", "/home/o/state/trees/p/1", "/tmp/b1/run", "/tmp/b1/run/../run", "/home/o/.claude"},
	}

	assert.Equal(t, []string{
		"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp", "--tmpfs", "/run",
		"--bind-fd", "3", "/home/o/.claude",
		"--bind-fd", "4", "/home/o/state/trees/p/1",
		"--bind-fd", "5", "/tmp/b1/run",
		"--ro-bind-try", "/tmp/review/work", "/tmp/review/work",
	}, allOpen(t, plan), "the device and process files are new mounts, a read path outside /tmp is under the read-only root, "+
		"a read path in a write path gets no bind of its own, and a path that is read and written is bound writable once")
}

func TestRun_APathThatIsNotAbsoluteGetsNoBind(t *testing.T) {
	t.Parallel()

	plan := sandbox.Plan{Read: []string{"", "tmp/x"}, Write: []string{"", ".", "work", "/tmp/w"}}

	assert.Equal(t, []string{
		"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp", "--tmpfs", "/run",
		"--bind-fd", "3", "/tmp/w",
	}, allOpen(t, plan), "bubblewrap would bind its own folder for an empty or relative path")
}

func TestView_APlanPathInTheRuntimeFolderIsBoundIntoTheNewOne(t *testing.T) {
	t.Parallel()

	plan := sandbox.Plan{Read: []string{"/run/user/7/podman/podman.sock", "/running"}, Write: []string{"/run/user/7/work"}}

	assert.Equal(t, append(newMounts(nil),
		"--ro-bind-try", "/run/user/7/podman/podman.sock", "/run/user/7/podman/podman.sock",
		"--bind-fd", "3", "/run/user/7/work",
	), allOpen(t, plan))
}

func TestRun_AFolderThatHoldsAClosedPathIsAMountOfItsOwn(t *testing.T) {
	t.Parallel()

	work, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	outer := filepath.Join(work, "outer")
	closed := filepath.Join(outer, "inner", "closed")
	require.NoError(t, os.MkdirAll(closed, 0o700))

	assert.Equal(t, map[string]bool{work: true, outer: true, filepath.Dir(closed): true},
		binds(sandbox.Plan{Write: []string{work}, DenyWrite: []string{closed, filepath.Join(work, "none", "closed")}}))
}
