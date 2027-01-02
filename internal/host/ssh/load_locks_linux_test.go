package ssh_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
)

// readUntilHeld reads the load of the host until the probe finds as many held slots as want, and returns that read.
func readUntilHeld(t *testing.T, h *ssh.Host, want int) model.HostLoad {
	t.Helper()

	var (
		got model.HostLoad
		err error
	)

	eventually(t, "the probe finds the held slots", func() bool {
		got, err = h.ReadLoad(t.Context())

		return err == nil && len(got.Held) == want
	})

	return got
}

func TestReadLoad_APosixLockOnASlotFileIsNotAHeldSlot(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	root := t.TempDir()
	class := filepath.Join(root, ".beehest", "slots", "default")
	require.NoError(t, os.MkdirAll(class, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(class, "2.lock"), nil, 0o600))

	slots, err := os.OpenRoot(class)
	require.NoError(t, err)

	t.Cleanup(func() {
		if cerr := slots.Close(); cerr != nil {
			t.Errorf("close the slot folder: %v", cerr)
		}
	})

	posix, err := slots.Create("1.lock")
	require.NoError(t, err)

	t.Cleanup(func() {
		if cerr := posix.Close(); cerr != nil {
			t.Errorf("close the file of the POSIX lock: %v", cerr)
		}
	})
	require.NoError(t, syscall.FcntlFlock(posix.Fd(), syscall.F_SETLK, &syscall.Flock_t{Type: syscall.F_WRLCK}))
	holdLock(t, filepath.Join(class, "2.lock"))

	h, err := ssh.New("gates", configRoot(root), localRunner{})
	require.NoError(t, err)

	got := readUntilHeld(t, h, 1)

	require.Len(t, got.Held, 1)
	assert.Equal(t, 2, got.Held[0].Lock, "the POSIX lock on slot 1 is no held slot")
}
