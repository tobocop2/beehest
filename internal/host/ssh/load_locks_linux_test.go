package ssh_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
)

// lockKey returns the MAJOR:MINOR:INODE text that /proc/locks prints for a file, with the Linux split of the device number.
func lockKey(st *syscall.Stat_t) string {
	dev := uint64(st.Dev)

	major := (dev >> 8 & 0xfff) | (dev >> 32 &^ 0xfff)
	minor := (dev & 0xff) | (dev >> 12 &^ 0xff)

	return fmt.Sprintf("%02x:%02x:%d", major, minor, uint64(st.Ino))
}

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

	requireFlock(t)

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

func TestReadLoad_TheRealScriptReadsTheUnitOfEachHolderFromItsCgroup(t *testing.T) {
	t.Parallel()

	requireFlock(t)

	root := t.TempDir()
	class := filepath.Join(root, ".beehest", "slots", "default")
	require.NoError(t, os.MkdirAll(class, 0o750))

	// Slot 1 is held by a job unit, slot 2 by a login session, and slot 3 by a process that has no cgroup file.
	cgroups := map[int]string{
		1: "0::/user.slice/user-1000.slice/user@1000.service/app.slice/beehest-rvprobe1.service\n",
		2: "0::/user.slice/user-1000.slice/session-3.scope\n",
	}
	procs := t.TempDir()

	var locks strings.Builder

	for lock := 1; lock <= 3; lock++ {
		file := filepath.Join(class, fmt.Sprintf("%d.lock", lock))
		require.NoError(t, os.WriteFile(file, nil, 0o600))
		holdLock(t, file)

		pid := 4240 + lock
		fmt.Fprintf(&locks, "%d: FLOCK  ADVISORY  WRITE %d %s 0 EOF\n", lock, pid, lockKey(statOf(t, file)))

		if text, ok := cgroups[lock]; ok {
			pidDir := filepath.Join(procs, strconv.Itoa(pid))
			require.NoError(t, os.MkdirAll(pidDir, 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(pidDir, "cgroup"), []byte(text), 0o600))
		}
	}

	locksFile := filepath.Join(t.TempDir(), "locks")
	require.NoError(t, os.WriteFile(locksFile, []byte(locks.String()), 0o600))

	h, err := ssh.New("gates", configRoot(root), localRunner{locks: locksFile, proc: procs})
	require.NoError(t, err)

	got := readUntilHeld(t, h, 3)

	units := map[int]string{}
	for _, held := range got.Held {
		units[held.Lock] = held.Unit
	}

	assert.Equal(t, map[int]string{1: "beehest-rvprobe1", 2: "", 3: ""}, units,
		"only a holder in a job unit has a unit, and a holder with no cgroup file has none")
}
