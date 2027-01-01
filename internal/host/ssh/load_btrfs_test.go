package ssh_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
)

const btrfsImageBytes = 256 << 20

// runTool runs a tool and fails the test with its output when it fails.
func runTool(t *testing.T, name string, args ...string) {
	t.Helper()

	out, err := exec.CommandContext(context.WithoutCancel(t.Context()), name, args...).CombinedOutput() //nolint:gosec // the test runs fixed tools on a volume of its own
	require.NoError(t, err, "%s %v: %s", name, args, out)
}

// btrfsVolume mounts a btrfs file system on a loop file, owned by the test user, and returns its folder.
// It skips when the host has no btrfs tools or cannot mount without a prompt.
func btrfsVolume(t *testing.T) string {
	t.Helper()

	if runtime.GOOS != "linux" {
		t.Skip("btrfs volumes exist on Linux only")
	}

	for _, tool := range []string{"mkfs.btrfs", "btrfs", "sudo"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on PATH, so there is no btrfs volume to test", tool)
		}
	}

	if err := exec.CommandContext(t.Context(), "sudo", "-n", "true").Run(); err != nil {
		t.Skip("sudo asks for a password, so the test cannot mount a btrfs volume")
	}

	dir := t.TempDir()
	image := filepath.Join(dir, "volume.img")
	mount := filepath.Join(dir, "mount")

	require.NoError(t, os.Mkdir(mount, 0o750))
	require.NoError(t, os.WriteFile(image, nil, 0o600))
	require.NoError(t, os.Truncate(image, btrfsImageBytes))
	runTool(t, "mkfs.btrfs", "-q", "-f", image)
	runTool(t, "sudo", "-n", "mount", "-o", "loop", image, mount)
	t.Cleanup(func() { runTool(t, "sudo", "-n", "umount", mount) })
	runTool(t, "sudo", "-n", "chown", strconv.Itoa(os.Getuid()), mount)

	return mount
}

// btrfsSubvolume makes a subvolume of the given name in the volume, owned by the test user, and returns its folder.
func btrfsSubvolume(t *testing.T, volume, name string) string {
	t.Helper()

	sub := filepath.Join(volume, name)

	runTool(t, "sudo", "-n", "btrfs", "subvolume", "create", sub)
	runTool(t, "sudo", "-n", "chown", strconv.Itoa(os.Getuid()), sub)

	return sub
}

// makeSlots makes the folder of two slot files under the root, and returns the folder.
func makeSlots(t *testing.T, root string) string {
	t.Helper()

	class := filepath.Join(root, ".beehest", "slots", "default")
	require.NoError(t, os.MkdirAll(class, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(class, "1.lock"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(class, "2.lock"), nil, 0o600))

	return class
}

// readHeld reads the held slots of the root until the kernel lists as many as want, and returns their lock numbers.
func readHeld(t *testing.T, root string, want int) []int {
	t.Helper()

	h, err := ssh.New("gates", configRoot(root), localRunner{})
	require.NoError(t, err)

	var got model.HostLoad

	eventually(t, "the kernel lists the held lock", func() bool {
		got, err = h.ReadLoad(t.Context())

		return err == nil && len(got.Held) == want
	})

	require.NoError(t, err)

	var held []int
	for _, slot := range got.Held {
		held = append(held, slot.Lock)
	}

	return held
}

func TestReadLoad_ASlotHeldOnABtrfsVolumeReadsAsHeld(t *testing.T) {
	t.Parallel()
	exectest.RequireFlock(t)

	// The value is the name of the subvolume that holds the slots. Empty means the top level of the volume.
	places := map[string]string{
		"the_top_level_of_the_volume": "",
		"a_subvolume_of_the_volume":   "sub",
	}

	for name, subvolume := range places {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := btrfsVolume(t)
			if subvolume != "" {
				root = btrfsSubvolume(t, root, subvolume)
			}

			holdLock(t, filepath.Join(makeSlots(t, root), "1.lock"))

			assert.Equal(t, []int{1}, readHeld(t, root, 1), "slot 1 is held and slot 2 is free")
		})
	}
}

func TestReadLoad_ASlotOfAnotherSubvolumeWithTheSameKeyIsNotTheSlotOfTheHolder(t *testing.T) {
	t.Parallel()
	exectest.RequireFlock(t)

	volume := btrfsVolume(t)
	holderRoot, readerRoot := btrfsSubvolume(t, volume, "subA"), btrfsSubvolume(t, volume, "subB")
	holderClass, readerClass := makeSlots(t, holderRoot), makeSlots(t, readerRoot)

	// The two slot files are the first files of two new subvolumes, so btrfs gives them the same inode number.
	require.Equal(t, statOf(t, filepath.Join(holderClass, "1.lock")).Ino, statOf(t, filepath.Join(readerClass, "1.lock")).Ino)
	holdLock(t, filepath.Join(holderClass, "1.lock"))

	assert.Equal(t, []int{1}, readHeld(t, holderRoot, 1), "the subvolume of the holder reads slot 1 as held")

	h, err := ssh.New("gates", configRoot(readerRoot), localRunner{})
	require.NoError(t, err)

	got, err := h.ReadLoad(t.Context())

	require.NoError(t, err)
	assert.Empty(t, got.Held, "the same key in another subvolume is a lock on another file")
}
