package cli_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// lockStub puts a stand-in for the lock command of this system on the PATH of the rig. It writes a line when it starts and one when it is told to end:
// by the close of its input on Linux, and by a signal on macOS. The returned function reads the lines.
func lockStub(t *testing.T, rig *flowRig) func() []string {
	t.Helper()

	dir := t.TempDir()
	log := filepath.Join(dir, "lines")
	name, script := "systemd-inhibit", "#!/bin/sh\necho held >> '"+log+"'\n/bin/cat\necho gone >> '"+log+"'\n"

	if runtime.GOOS == "darwin" {
		name = "caffeinate"
		script = "#!/bin/sh\ntrap 'echo gone >> \"" + log + "\"; kill $!; exit 0' TERM\n/bin/sleep 600 &\necho held >> '" + log + "'\nwait $!\n"
	}

	require.NoError(t, exectest.Write(filepath.Join(dir, name), script))
	rig.env["PATH"] = dir

	return func() []string {
		text, err := os.ReadFile(log) //nolint:gosec // a file of the test
		if err != nil {
			return nil
		}

		return strings.Fields(string(text))
	}
}

func waitForLines(t *testing.T, lines func() []string, want ...string) {
	t.Helper()

	require.Eventually(t, func() bool { return assert.ObjectsAreEqual(want, lines()) }, serveWait, 10*time.Millisecond, "want the lines %v", want)
}

func TestServe_HoldsTheSleepLockOnlyWhileARunIsActive(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	rig := newRig(t)
	rig.runner.setActive(true, nil)
	lines := lockStub(t, rig)

	done := startServe(t, rig)
	waitForLines(t, lines, "held")

	rig.runner.setActive(false, errors.New("the store does not answer"))
	reads := rig.runner.activeReads()
	require.Eventually(t, func() bool { return rig.runner.activeReads() > reads }, serveWait, 10*time.Millisecond)
	assert.Equal(t, []string{"held"}, lines(), "a read that fails leaves the lock as it is")

	rig.runner.setActive(false, nil)
	waitForLines(t, lines, "held", "gone")

	rig.runner.setActive(true, nil)
	waitForLines(t, lines, "held", "gone", "held")

	signalSelf(t, syscall.SIGTERM)

	got := <-done
	assert.Equal(t, 0, got.code, got.stderr)
	assert.Equal(t, []string{"held", "gone", "held", "gone"}, lines(), "the lock is gone when the command returns")
	assert.NotContains(t, got.stderr, "can sleep")
}

func TestServe_WithNoActiveRunStartsNoLockCommand(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	rig := newRig(t)
	lines := lockStub(t, rig)

	done := startServe(t, rig)
	require.Eventually(t, func() bool { return rig.runner.activeReads() > 0 }, serveWait, 10*time.Millisecond)
	signalSelf(t, syscall.SIGTERM)

	got := <-done
	assert.Equal(t, 0, got.code, got.stderr)
	assert.Empty(t, lines())
}

func TestServe_AMissingLockCommandGivesOneLineAndTheEngineGoesOn(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	rig := newRig(t)
	rig.runner.setActive(true, nil)
	rig.env["PATH"] = t.TempDir()

	done := startServe(t, rig)
	// Two reads after the first one, so a second line would have been written.
	require.Eventually(t, func() bool { return rig.runner.activeReads() >= 3 }, serveWait, 10*time.Millisecond)
	signalSelf(t, syscall.SIGTERM)

	got := <-done
	assert.Equal(t, 0, got.code, got.stderr)
	assert.Equal(t, 1, strings.Count(got.stderr, "beehest serve: the machine can sleep during a run: "), got.stderr)
}

func TestServe_AReadThatHangsDoesNotHoldTheStopAndTakesNoLockAfterIt(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	rig := newRig(t)
	rig.runner.setActive(true, nil)
	rig.runner.activeHang = make(chan struct{})
	lines := lockStub(t, rig)

	done := startServe(t, rig)
	require.Eventually(t, func() bool { return rig.runner.activeReads() == 1 }, serveWait, 10*time.Millisecond)
	signalSelf(t, syscall.SIGTERM)

	got := <-done
	assert.Equal(t, 0, got.code, got.stderr)

	close(rig.runner.activeHang)
	assert.Never(t, func() bool { return len(lines()) > 0 }, 300*time.Millisecond, 10*time.Millisecond, "the read ended after the stop")
}
