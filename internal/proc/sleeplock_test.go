package proc

import (
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// lockProgram writes a program of the test under name and returns its folder and the file that it may write.
func lockProgram(t *testing.T, name, body string) (dir, log string) {
	t.Helper()

	dir = t.TempDir()
	log = filepath.Join(dir, "log")
	script := "#!/bin/sh\nLOG='" + log + "'\n" + body + "\n"
	require.NoError(t, exectest.Write(filepath.Join(dir, name), script))

	return dir, log
}

func logText(log string) string {
	text, err := os.ReadFile(log) //nolint:gosec // a file of the test
	if err != nil {
		return ""
	}

	return string(text)
}

func TestSleepLock_EachSystemHasItsCommand(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"caffeinate", "-i", "-w", "42"}, sleepLockCommand("darwin", 42))
	assert.Equal(t, []string{"systemd-inhibit", "--what=idle", "--who=beehest", "--why=a run is active", "cat"}, sleepLockCommand("linux", 42))
	assert.Nil(t, sleepLockCommand("plan9", 42))
}

func TestSleepLock_HoldStartsOneCommandAndReleaseEndsItByItsInput(t *testing.T) {
	t.Parallel()

	dir, log := lockProgram(t, "systemd-inhibit", "echo \"$*\" >> \"$LOG\"\n/bin/cat\necho ended >> \"$LOG\"")

	var said []string

	lock := NewSleepLock("linux", dir, func(line string) { said = append(said, line) })

	lock.Release()
	lock.Hold()
	require.Eventually(t, func() bool { return logText(log) != "" }, 10*time.Second, 10*time.Millisecond)
	lock.Hold()

	group, err := syscall.Getpgid(lock.cmd.Process.Pid)
	require.NoError(t, err)
	assert.NotEqual(t, syscall.Getpgrp(), group, "a Ctrl-C of the terminal does not reach the lock command")

	lock.Release()
	lock.Release()

	assert.Equal(t, "--what=idle --who=beehest --why=a run is active cat\nended\n", logText(log))
	assert.Empty(t, said)
}

func TestSleepLock_CaffeinateWatchesThisProcessAndReleaseEndsItByASignal(t *testing.T) {
	t.Parallel()

	dir, log := lockProgram(t, "caffeinate", "trap 'echo ended >> \"$LOG\"; kill $!; exit 0' TERM\n/bin/sleep 600 &\necho \"$*\" >> \"$LOG\"\nwait $!")
	lock := NewSleepLock("darwin", dir, func(string) {})

	lock.Hold()
	require.Eventually(t, func() bool { return logText(log) != "" }, 10*time.Second, 10*time.Millisecond)

	began := time.Now()
	lock.Release()

	assert.Less(t, time.Since(began), sleepLockEnd, "the command does not wait for its input")
	assert.Equal(t, "-i -w "+strconv.Itoa(os.Getpid())+"\nended\n", logText(log))
}

func TestSleepLock_ACommandThatEndsOnItsOwnIsSaidOnceAndTheLockStaysOff(t *testing.T) {
	t.Parallel()

	dir, log := lockProgram(t, "systemd-inhibit", "echo start >> \"$LOG\"\necho 'Failed to inhibit: Access denied' >&2\nexit 1")

	var said []string

	lock := NewSleepLock("linux", dir, func(line string) { said = append(said, line) })

	require.Eventually(t, func() bool {
		lock.Hold()

		return len(said) > 0
	}, 10*time.Second, 10*time.Millisecond)

	lock.Hold()
	lock.Release()

	require.Len(t, said, 1)
	assert.Contains(t, said[0], "the machine can sleep during a run: ")
	assert.Contains(t, said[0], "exit status 1 Failed to inhibit: Access denied")
	assert.Equal(t, "start\n", logText(log))
}

func TestSleepLock_AMissingCommandOrAnUnknownSystemIsSaidOnce(t *testing.T) {
	t.Parallel()

	for goos, want := range map[string]string{"linux": "systemd-inhibit: executable file not found", "plan9": "beehest has no sleep lock for plan9"} {
		var said []string

		lock := NewSleepLock(goos, t.TempDir(), func(line string) { said = append(said, line) })
		lock.Hold()
		lock.Hold()
		lock.Release()

		require.Len(t, said, 1, goos)
		assert.Contains(t, said[0], want)
	}
}

func TestSleepLock_ACommandThatCannotStartIsSaidOnce(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, "caffeinate"), "not a program"))

	var said []string

	lock := NewSleepLock("darwin", dir, func(line string) { said = append(said, line) })
	lock.Hold()
	lock.Hold()
	lock.Release()

	require.Len(t, said, 1)
	assert.Contains(t, said[0], "exec format error")
}

func TestSleepLock_ACommandThatIgnoresItsInputIsKilled(t *testing.T) {
	t.Parallel()

	dir, log := lockProgram(t, "systemd-inhibit", "echo start >> \"$LOG\"\nexec /bin/sleep 600")
	lock := NewSleepLock("linux", dir, func(string) {})

	lock.Hold()
	require.Eventually(t, func() bool { return logText(log) != "" }, 10*time.Second, 10*time.Millisecond)

	began := time.Now()
	lock.Release()

	assert.GreaterOrEqual(t, time.Since(began), sleepLockEnd)
	assert.Less(t, time.Since(began), time.Minute)
}
