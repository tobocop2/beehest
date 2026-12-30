package proc

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lockProgram writes a program of the test under name and returns its folder and the file that it may write.
func lockProgram(t *testing.T, name, body string) (dir, log string) {
	t.Helper()

	dir = t.TempDir()
	log = filepath.Join(dir, "log")
	script := "#!/bin/sh\nLOG='" + log + "'\n" + body + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700)) //nolint:gosec // a program of the test

	return dir, log
}

func logText(log string) string {
	text, err := os.ReadFile(log) //nolint:gosec // a file of the test
	if err != nil {
		return ""
	}

	return string(text)
}

func TestSleepLock_EachSystemRunsItsCommandOverAPipe(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"caffeinate", "-i", "cat"}, sleepLockCommand("darwin"))
	assert.Equal(t, []string{"systemd-inhibit", "--what=idle", "--who=beehest", "--why=a run is active", "cat"}, sleepLockCommand("linux"))
	assert.Nil(t, sleepLockCommand("plan9"))
}

func TestSleepLock_HoldStartsOneCommandAndReleaseEndsItByItsInput(t *testing.T) {
	t.Parallel()

	dir, log := lockProgram(t, "caffeinate", "echo \"$*\" >> \"$LOG\"\n/bin/cat\necho ended >> \"$LOG\"")

	var said []string

	lock := NewSleepLock("darwin", dir, func(line string) { said = append(said, line) })

	lock.Release()
	lock.Hold()
	require.Eventually(t, func() bool { return logText(log) != "" }, 10*time.Second, 10*time.Millisecond)
	lock.Hold()

	group, err := syscall.Getpgid(lock.cmd.Process.Pid)
	require.NoError(t, err)
	assert.NotEqual(t, syscall.Getpgrp(), group, "a Ctrl-C of the terminal does not reach the lock command")

	lock.Release()
	lock.Release()

	assert.Equal(t, "-i cat\nended\n", logText(log))
	assert.Empty(t, said)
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

	for goos, want := range map[string]string{"linux": "systemd-inhibit", "plan9": "beehest has no sleep lock for plan9"} {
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
	require.NoError(t, os.WriteFile(filepath.Join(dir, "caffeinate"), []byte("not a program"), 0o700)) //nolint:gosec // a file of the test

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

	dir, log := lockProgram(t, "caffeinate", "echo start >> \"$LOG\"\nexec /bin/sleep 600")
	lock := NewSleepLock("darwin", dir, func(string) {})

	lock.Hold()
	require.Eventually(t, func() bool { return logText(log) != "" }, 10*time.Second, 10*time.Millisecond)

	began := time.Now()
	lock.Release()

	assert.GreaterOrEqual(t, time.Since(began), sleepLockEnd)
	assert.Less(t, time.Since(began), time.Minute)
}
