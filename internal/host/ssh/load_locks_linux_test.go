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

func TestReadLoad_ALockOnAnotherDeviceWithTheSameInodeIsNotTheSlot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	class := filepath.Join(root, ".beehest", "slots", "default")
	require.NoError(t, os.MkdirAll(class, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(class, "1.lock"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(class, "2.lock"), nil, 0o600))

	first, second := statOf(t, filepath.Join(class, "1.lock")), statOf(t, filepath.Join(class, "2.lock"))
	// Lock 1 is listed on device ff:ff with the inode of the slot file, as a lock of another file system would be. Lock 2 is listed with its own device.
	locks := fmt.Sprintf("1: FLOCK  ADVISORY  WRITE 4242 ff:ff:%d 0 EOF\n2: FLOCK  ADVISORY  WRITE 4243 %s 0 EOF\n", uint64(first.Ino), lockKey(second))
	locksFile := filepath.Join(t.TempDir(), "locks")
	require.NoError(t, os.WriteFile(locksFile, []byte(locks), 0o600))

	h, err := ssh.New("gates", configRoot(root), localRunner{locks: locksFile})
	require.NoError(t, err)

	got, err := h.ReadLoad(t.Context())

	require.NoError(t, err)
	require.Len(t, got.Held, 1, "only the lock with the device of the slot file is held")
	assert.Equal(t, 2, got.Held[0].Lock)
	assert.Equal(t, 4243, got.Held[0].PID)
}

func TestReadLoad_ALockListedTwiceForOneProcessIsOneHeldSlot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	class := filepath.Join(root, ".beehest", "slots", "default")
	require.NoError(t, os.MkdirAll(class, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(class, "2.lock"), nil, 0o600))

	key := lockKey(statOf(t, filepath.Join(class, "2.lock")))
	// Process 4243 is listed twice for the lock, as a read of /proc/locks that repeats a line lists it. Process 4244 is a second holder, and the read keeps it.
	locks := fmt.Sprintf("1: FLOCK  ADVISORY  WRITE 4243 %[1]s 0 EOF\n2: FLOCK  ADVISORY  WRITE 4243 %[1]s 0 EOF\n3: FLOCK  ADVISORY  WRITE 4244 %[1]s 0 EOF\n", key)
	locksFile := filepath.Join(t.TempDir(), "locks")
	require.NoError(t, os.WriteFile(locksFile, []byte(locks), 0o600))

	h, err := ssh.New("gates", configRoot(root), localRunner{locks: locksFile})
	require.NoError(t, err)

	got, err := h.ReadLoad(t.Context())

	require.NoError(t, err)
	require.Len(t, got.Held, 2, "each process that holds the lock counts once")
	assert.Equal(t, 4243, got.Held[0].PID)
	assert.Equal(t, 4244, got.Held[1].PID)
}

func TestReadLoad_OneProcessHoldingTwoSlotFilesHoldsBothSlots(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	class := filepath.Join(root, ".beehest", "slots", "default")
	require.NoError(t, os.MkdirAll(class, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(class, "1.lock"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(class, "2.lock"), nil, 0o600))

	first, second := lockKey(statOf(t, filepath.Join(class, "1.lock"))), lockKey(statOf(t, filepath.Join(class, "2.lock")))
	// One process holds a lock on each slot file. The line for the other slot file must not hide the line for this one.
	locks := fmt.Sprintf("1: FLOCK  ADVISORY  WRITE 4243 %s 0 EOF\n2: FLOCK  ADVISORY  WRITE 4243 %s 0 EOF\n", first, second)
	locksFile := filepath.Join(t.TempDir(), "locks")
	require.NoError(t, os.WriteFile(locksFile, []byte(locks), 0o600))

	h, err := ssh.New("gates", configRoot(root), localRunner{locks: locksFile})
	require.NoError(t, err)

	got, err := h.ReadLoad(t.Context())

	require.NoError(t, err)
	require.Len(t, got.Held, 2, "a process that holds two slot files holds two slots")
	assert.Equal(t, 1, got.Held[0].Lock)
	assert.Equal(t, 2, got.Held[1].Lock)
	assert.Equal(t, 4243, got.Held[0].PID)
	assert.Equal(t, 4243, got.Held[1].PID)
}

// listsPosixLock reports whether the text of /proc/locks has a POSIX lock line with the key.
func listsPosixLock(locks, key string) bool {
	for _, line := range strings.Split(locks, "\n") {
		if strings.Contains(line, "POSIX") && strings.Contains(line, key) {
			return true
		}
	}

	return false
}

func TestReadLoad_ALockListedWithPidZeroKeepsItsSlotHeldAndTheOtherSlotsRead(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	class := filepath.Join(root, ".beehest", "slots", "default")
	require.NoError(t, os.MkdirAll(class, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(class, "1.lock"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(class, "2.lock"), nil, 0o600))

	first, second := statOf(t, filepath.Join(class, "1.lock")), statOf(t, filepath.Join(class, "2.lock"))
	// The kernel lists pid 0 for a holder in another pid namespace.
	locks := fmt.Sprintf("1: FLOCK  ADVISORY  WRITE 0 %s 0 EOF\n2: FLOCK  ADVISORY  WRITE 4243 %s 0 EOF\n", lockKey(first), lockKey(second))
	locksFile := filepath.Join(t.TempDir(), "locks")
	require.NoError(t, os.WriteFile(locksFile, []byte(locks), 0o600))

	h, err := ssh.New("gates", configRoot(root), localRunner{locks: locksFile})
	require.NoError(t, err)

	got, err := h.ReadLoad(t.Context())

	require.NoError(t, err)
	require.Len(t, got.Held, 2)
	assert.Equal(t, 1, got.Held[0].Lock)
	assert.Zero(t, got.Held[0].PID, "no holder is named, and the slot is still held")
	assert.Equal(t, 2, got.Held[1].Lock)
	assert.Equal(t, 4243, got.Held[1].PID)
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

	var got model.HostLoad

	posixKey := lockKey(statOf(t, filepath.Join(class, "1.lock")))

	// A read of /proc/locks in several chunks can miss a line while other locks change on a busy host, so the test waits for each fact it asserts.
	eventually(t, "the kernel lists the POSIX lock of the first slot file", func() bool {
		locks, readErr := os.ReadFile("/proc/locks")

		return readErr == nil && listsPosixLock(string(locks), posixKey)
	})
	eventually(t, "the kernel lists the lock of the second slot", func() bool {
		got, err = h.ReadLoad(t.Context())

		return err == nil && len(got.Held) > 0
	})

	require.Len(t, got.Held, 1)
	assert.Equal(t, 2, got.Held[0].Lock, "the POSIX lock on slot 1 is no held slot")
}

func TestReadLoad_TheRealScriptReadsTheUnitOfEachHolderFromItsCgroup(t *testing.T) {
	t.Parallel()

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

	got, err := h.ReadLoad(t.Context())

	require.NoError(t, err)
	require.Len(t, got.Held, 3)

	units := map[int]string{}
	for _, held := range got.Held {
		units[held.Lock] = held.Unit
	}

	assert.Equal(t, map[int]string{1: "beehest-rvprobe1", 2: "", 3: ""}, units,
		"only a holder in a job unit has a unit, and a holder with no cgroup file has none")
}
