package ssh_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
)

const loadCall = "timeout 8 sh -c"

// loadHead is the part of an answer that every host prints before the df text.
const loadHead = "beehest-load 0.42 0.30 0.25\nbeehest-cores 4\nbeehest-waiting-count 0\n"

// readAnswer returns what ReadLoad makes of a machine that answers the read with text.
func readAnswer(t *testing.T, text string) (model.HostLoad, error) {
	t.Helper()

	m := sshtest.New(hosttest.Working)
	m.Say = map[string]string{loadCall: text}
	h, _, _ := newHost(t, m, config())

	return h.ReadLoad(t.Context())
}

func TestReadLoad_ReadsEveryFigureOfAFullAnswer(t *testing.T) {
	t.Parallel()

	text := "beehest-load 0.42 0.30 0.25\nbeehest-cores 4\nbeehest-pressure avg10=1.50\nbeehest-waiting-count 2\n" +
		"beehest-held default 1 4242 beehest-abc123.service\nbeehest-held default 2 4243\nbeehest-held gate 1 4244 session-3.scope\n" +
		"beehest-df\n" + hosttest.DF

	got, err := readAnswer(t, text)
	require.NoError(t, err)

	assert.Equal(t, model.HostLoad{
		One: 0.42, Five: 0.30, Fifteen: 0.25, Cores: 4, Pressure: 1.5, PressureKnown: true,
		Disk:    model.DiskReading{FreeBytes: 94371840 * 1024, Readable: true},
		Waiting: 2,
		Held: []model.SlotHolder{
			{Class: "default", Lock: 1, PID: 4242, Unit: "beehest-abc123"},
			{Class: "default", Lock: 2, PID: 4243},
			{Class: "gate", Lock: 1, PID: 4244},
		},
	}, got)
}

func TestReadLoad_AHostWithNoPressureFileHasNoPressureAndNoSlotHeld(t *testing.T) {
	t.Parallel()

	got, err := readAnswer(t, loadHead+"beehest-df\n"+hosttest.DF)
	require.NoError(t, err)

	assert.False(t, got.PressureKnown)
	assert.Zero(t, got.Pressure)
	assert.Empty(t, got.Held)
	assert.Equal(t, 4, got.Cores)
}

func TestReadLoad_RefusesAnAnswerItCannotReadWhole(t *testing.T) {
	t.Parallel()

	tail := "beehest-df\n" + hosttest.DF

	cases := map[string]string{
		"empty_output":         "",
		"no_disk_part":         loadHead,
		"unreadable_disk":      loadHead + "beehest-df\ndf: cannot read the disk\n",
		"bad_load_number":      "beehest-load abc 0.30 0.25\nbeehest-cores 4\nbeehest-waiting-count 0\n" + tail,
		"negative_load":        "beehest-load -1 0.30 0.25\nbeehest-cores 4\nbeehest-waiting-count 0\n" + tail,
		"infinite_load":        "beehest-load Inf 0.30 0.25\nbeehest-cores 4\nbeehest-waiting-count 0\n" + tail,
		"two_load_figures":     "beehest-load 0.42 0.30\nbeehest-cores 4\nbeehest-waiting-count 0\n" + tail,
		"no_cores":             "beehest-load 0.42 0.30 0.25\nbeehest-cores\nbeehest-waiting-count 0\n" + tail,
		"zero_cores":           "beehest-load 0.42 0.30 0.25\nbeehest-cores 0\nbeehest-waiting-count 0\n" + tail,
		"missing_cores_line":   "beehest-load 0.42 0.30 0.25\nbeehest-waiting-count 0\n" + tail,
		"negative_waiting":     "beehest-load 0.42 0.30 0.25\nbeehest-cores 4\nbeehest-waiting-count -1\n" + tail,
		"load_line_twice":      loadHead + "beehest-load 0.42 0.30 0.25\n" + tail,
		"unknown_line":         loadHead + "beehest-mystery 1\n" + tail,
		"pressure_without_key": loadHead + "beehest-pressure 1.5\n" + tail,
		"two_pressure_figures": loadHead + "beehest-pressure avg10=1.5 avg60=2\n" + tail,
		"bad_pressure_number":  loadHead + "beehest-pressure avg10=high\n" + tail,
		"held_with_no_pid":     loadHead + "beehest-held default 1\n" + tail,
		"held_with_five_words": loadHead + "beehest-held default 1 4242 beehest-a.service extra\n" + tail,
		"held_bad_class":       loadHead + "beehest-held -x 1 4242\n" + tail,
		"held_lock_zero":       loadHead + "beehest-held default 0 4242\n" + tail,
	}

	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := readAnswer(t, text)

			require.ErrorIs(t, err, ssh.ErrLoadText)
			assert.Equal(t, model.HostLoad{}, got, "a reading that failed carries no figure")
		})
	}
}

func TestReadLoad_ASlotWhoseHolderPidTheKernelDoesNotNameIsHeldWithPidZero(t *testing.T) {
	t.Parallel()

	for name, pid := range map[string]string{"zero": "0", "negative": "-1", "not_a_number": "abc", "overflow": "99999999999999999999"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := readAnswer(t, loadHead+"beehest-held default 1 "+pid+"\nbeehest-held default 2 4243\nbeehest-df\n"+hosttest.DF)

			require.NoError(t, err)
			assert.Equal(t, []model.SlotHolder{
				{Class: "default", Lock: 1},
				{Class: "default", Lock: 2, PID: 4243},
			}, got.Held, "the slot with no named holder is held and the next slot reads as usual")
		})
	}
}

func TestReadLoad_AnUnreadableDiskKeepsTheDiskError(t *testing.T) {
	t.Parallel()

	_, err := readAnswer(t, loadHead+"beehest-df\ndf: cannot read the disk\n")

	require.ErrorIs(t, err, host.ErrDiskText)
}

func TestReadLoad_AFailedCallIsAnErrorThatIsNotATimeout(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	m.Fail = map[string]int{loadCall: 3}
	h, _, _ := newHost(t, m, config())

	_, err := h.ReadLoad(t.Context())

	require.ErrorIs(t, err, link.ErrCommand)
	assert.NotErrorIs(t, err, ssh.ErrNoAnswer)
}

func TestReadLoad_AMachineThatIsOfflineIsADroppedLink(t *testing.T) {
	t.Parallel()

	h, _, _ := newHost(t, sshtest.New(hosttest.Unreachable), config())

	_, err := h.ReadLoad(t.Context())

	require.ErrorIs(t, err, link.ErrDropped)
}

func TestReadLoad_MakesOneReadOnlyCallWithTheHostLimit(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	m.Say = map[string]string{loadCall: loadHead + "beehest-df\n" + hosttest.DF}
	h, _, _ := newHost(t, m, config())

	_, err := h.ReadLoad(t.Context())
	require.NoError(t, err)

	assert.Equal(t, 1, calledWith(m, loadCall), "the read is one call that the host limits with timeout")

	for _, call := range words(m) {
		assert.NotContains(t, call, "mkdir", "the read changes nothing")
	}
}

// hangingRunner answers every call that the read script makes only when the context ends, as a link that never answers. Other calls go to the machine.
type hangingRunner struct{ machine *sshtest.Machine }

func (r hangingRunner) Run(ctx context.Context, args []string) model.CommandResult {
	if !strings.Contains(strings.Join(args, " "), " timeout 8 ") {
		return r.machine.SSH().Run(ctx, args)
	}

	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
	}

	return model.CommandResult{ExitCode: 130, Stderr: "canceled"}
}

func TestReadLoad_ALinkThatNeverAnswersEndsAsNoAnswerWithinTheTimeout(t *testing.T) {
	t.Parallel()

	runner := hangingRunner{machine: sshtest.New(hosttest.Working)}

	h, err := ssh.New("gates", config(), runner, ssh.WithReadTimeout(100*time.Millisecond))
	require.NoError(t, err)

	start := time.Now()
	_, err = h.ReadLoad(t.Context())

	require.ErrorIs(t, err, ssh.ErrNoAnswer)
	require.ErrorContains(t, err, "no answer in 100ms")
	assert.Less(t, time.Since(start), 3*time.Second)
}

func TestReadLoad_ACallerDeadlineShorterThanTheTimeoutIsTheWaitTheErrorNames(t *testing.T) {
	t.Parallel()

	// The error names the time left when the read starts, which is the deadline less the delay of the caller. The wait is a whole number of milliseconds from 1 up to the deadline, and a wait from the grain of 50 ms up is a multiple of 50 ms.
	for name, tc := range map[string]struct {
		deadline time.Duration
		least    int
	}{
		"at_the_grain_or_above": {300 * time.Millisecond, 250},
		"under_the_grain":       {40 * time.Millisecond, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			runner := hangingRunner{machine: sshtest.New(hosttest.Working)}

			h, err := ssh.New("gates", config(), runner)
			require.NoError(t, err)

			ctx, cancel := context.WithTimeout(t.Context(), tc.deadline)
			defer cancel()

			_, err = h.ReadLoad(ctx)

			require.ErrorIs(t, err, ssh.ErrNoAnswer)
			assert.Regexp(t, `^no answer in \d+ms$`, err.Error())

			wait, perr := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(err.Error(), "no answer in "), "ms"))
			require.NoError(t, perr)
			assert.GreaterOrEqual(t, wait, tc.least)
			assert.LessOrEqual(t, wait, int(tc.deadline.Milliseconds()))
		})
	}
}

func TestReadLoad_ACallerDeadlineLongerThanTheTimeoutLeavesTheTimeoutAsTheWait(t *testing.T) {
	t.Parallel()

	runner := hangingRunner{machine: sshtest.New(hosttest.Working)}

	h, err := ssh.New("gates", config(), runner, ssh.WithReadTimeout(100*time.Millisecond))
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
	defer cancel()

	_, err = h.ReadLoad(ctx)

	require.ErrorIs(t, err, ssh.ErrNoAnswer)
	require.ErrorContains(t, err, "no answer in 100ms")
}

func TestReadLoad_ACancelledCallIsNotANoAnswer(t *testing.T) {
	t.Parallel()

	runner := hangingRunner{machine: sshtest.New(hosttest.Working)}

	h, err := ssh.New("gates", config(), runner)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = h.ReadLoad(ctx)

	require.Error(t, err)
	assert.NotErrorIs(t, err, ssh.ErrNoAnswer)
}

// localRunner runs the remote words of a call in a real shell on this machine, so the quoting and the script run as they do on the host.
// A locks file that is not empty replaces /proc/locks in the words, so a test can plan what the kernel lists.
// A first folder goes at the head of PATH in the words, so a test can put a fake tool first.
// A proc folder replaces the /proc of the holders, the fd tables and the cgroup files, so a test can plan them.
type localRunner struct{ locks, first, proc string }

func (r localRunner) Run(ctx context.Context, args []string) model.CommandResult {
	at := 0

	for i, arg := range args {
		if arg == "--" {
			at = i

			break
		}
	}

	var stdout, stderr bytes.Buffer

	command := strings.Join(args[at+2:], " ")
	if r.locks != "" {
		command = strings.ReplaceAll(command, "/proc/locks", r.locks)
	}

	if r.proc != "" {
		command = strings.Replace(command, "proc=/proc\n", "proc="+r.proc+"\n", 1)
	}

	if r.first != "" {
		command = "PATH=" + r.first + ":$PATH; " + command
	}

	cmd := exec.CommandContext(ctx, "sh", "-c", command) //nolint:gosec // the test runs the words that the adapter sent, under a real shell
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	result := model.CommandResult{}

	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			result.ExitCode = exit.ExitCode()
		} else {
			result.ExitCode = 1
		}
	}

	result.Stdout, result.Stderr = stdout.String(), stderr.String()

	return result
}

// holdLock holds the lock file with a real flock until the test ends, and returns once the kernel lists the lock.
func holdLock(t *testing.T, lockFile string) {
	t.Helper()

	cmd := exec.CommandContext(context.WithoutCancel(t.Context()), "flock", lockFile, "sleep", "60") //nolint:gosec // the test holds a lock file of its own temp folder
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, cmd.Start())

	t.Cleanup(func() {
		// A group that ended on its own gives ESRCH: nothing is left to stop.
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Errorf("kill the lock holder: %v", err)
		}

		var killed *exec.ExitError
		if err := cmd.Wait(); err != nil && !errors.As(err, &killed) {
			t.Errorf("wait for the lock holder: %v", err)
		}
	})
}

func TestReadLoad_TheRealScriptReportsTheHeldSlotAndTheFreeSlotOfARealFolder(t *testing.T) {
	t.Parallel()

	requireFlock(t)

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc")
	}

	root := t.TempDir()
	class := filepath.Join(root, ".beehest", "slots", "default")
	require.NoError(t, os.MkdirAll(class, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(class, "1.lock"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(class, "2.lock"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".beehest", "beehest-w1.waiting"), nil, 0o600))
	holdLock(t, filepath.Join(class, "1.lock"))

	h, err := ssh.New("gates", configRoot(root), localRunner{})
	require.NoError(t, err)

	var got model.HostLoad

	eventually(t, "the kernel lists the held lock", func() bool {
		got, err = h.ReadLoad(t.Context())

		return err == nil && len(got.Held) == 1
	})

	require.NoError(t, err)
	assert.Equal(t, "default", got.Held[0].Class)
	assert.Equal(t, 1, got.Held[0].Lock, "lock 2 is free and is not listed")
	assert.Positive(t, got.Held[0].PID)
	assert.Equal(t, 1, got.Waiting)
	assert.Positive(t, got.Cores)
	assert.True(t, got.Disk.Readable)
}

func TestReadLoad_TheRealScriptOfAHostWithNoSlotFolderHoldsNothing(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc")
	}

	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".beehest"), 0o750))

	h, err := ssh.New("gates", configRoot(root), localRunner{})
	require.NoError(t, err)

	got, err := h.ReadLoad(t.Context())

	require.NoError(t, err)
	assert.Empty(t, got.Held)
	assert.Zero(t, got.Waiting)
}

// statOf returns the Unix file record of the path.
func statOf(t *testing.T, file string) *syscall.Stat_t {
	t.Helper()

	info, err := os.Stat(file)
	require.NoError(t, err)

	st, ok := info.Sys().(*syscall.Stat_t) // os.Stat of a file on a Unix machine carries a Stat_t
	require.True(t, ok)

	return st
}

// lockKey returns the MAJOR:MINOR:INODE text that /proc/locks prints for a file, with the Linux split of the device number.
func lockKey(st *syscall.Stat_t) string {
	dev := uint64(st.Dev)

	major := (dev >> 8 & 0xfff) | (dev >> 32 &^ 0xfff)
	minor := (dev & 0xff) | (dev >> 12 &^ 0xff)

	return fmt.Sprintf("%02x:%02x:%d", major, minor, uint64(st.Ino))
}

func TestReadLoad_ALockOnAnotherDeviceWithTheSameInodeIsNotTheSlot(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc and uses GNU stat")
	}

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

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc and uses GNU stat")
	}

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

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc and uses GNU stat")
	}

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

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc and uses GNU stat")
	}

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

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc")
	}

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

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc and uses GNU stat")
	}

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
