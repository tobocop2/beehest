package ssh_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

func TestSlotWrap_OnlyTheJobThatTakesASlotStampsItsLockFile(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	folder := t.TempDir()
	lock := filepath.Join(folder, "1.lock")
	require.NoError(t, os.WriteFile(lock, nil, 0o600))

	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(lock, old, old))

	slot := model.Slot{Class: "bench", Count: 1}
	marker := filepath.Join(folder, "waiting")
	job := func(command string) *exec.Cmd {
		script := host.SlotWrap(slot, model.ShellQuote(folder), model.ShellQuote(marker), command)

		return exec.CommandContext(t.Context(), "sh", "-c", script) //nolint:gosec // the job script under test
	}

	release := filepath.Join(folder, "release")
	first := exec.CommandContext(t.Context(), "flock", lock, "sh", "-c", "while ! test -e \"$1\"; do sleep 0.05; done", "sh", release) //nolint:gosec // a folder of the test
	require.NoError(t, first.Start())
	require.Eventually(t, func() bool {
		return exec.CommandContext(t.Context(), "flock", "-n", lock, "true").Run() != nil //nolint:gosec // a file of the test
	}, 10*time.Second, 10*time.Millisecond)

	waiter := job("true")
	require.NoError(t, waiter.Start())
	require.Eventually(t, func() bool { return exists(marker) }, 10*time.Second, 10*time.Millisecond, "the job found no slot")

	info, err := os.Stat(lock)
	require.NoError(t, err)
	assert.WithinDuration(t, old, info.ModTime(), time.Second, "a try leaves the time")

	require.NoError(t, os.WriteFile(release, nil, 0o600))
	require.NoError(t, first.Wait())
	require.NoError(t, waiter.Wait())

	info, err = os.Stat(lock)
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), info.ModTime(), time.Minute, "the take stamps the file")

	took, err := os.ReadFile(filepath.Clean(lock))
	require.NoError(t, err)

	up, err := os.ReadFile("/proc/uptime")
	require.NoError(t, err)

	at, err := strconv.ParseFloat(strings.TrimSpace(string(took)), 64)
	require.NoError(t, err, "the take writes the uptime of the host")

	now, err := strconv.ParseFloat(strings.Fields(string(up))[0], 64)
	require.NoError(t, err)
	assert.InDelta(t, now, at, 60)
}
