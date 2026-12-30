package proc

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

func TestProbe_AHangupOfTheGroupDoesNotEndSystemdRun(t *testing.T) {
	t.Parallel()

	underAGroupStop(t, "systemd-run", "printf '$'", func(t *testing.T, program string) {
		t.Helper()

		expands, err := platformHooks{systemdRun: program}.probe(t.Context(), false)

		require.NoError(t, err)
		require.True(t, expands)
	})
}

func TestStopScope_AHangupOfTheGroupDoesNotEndSystemctl(t *testing.T) {
	t.Parallel()

	underAGroupStop(t, "systemctl", "exit 0", func(t *testing.T, program string) {
		t.Helper()

		require.NoError(t, platformHooks{systemctl: program}.stopScope(t.Context(), "beehest-test"))
	})
}

func TestProbe_ACancelEndsSystemdRun(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	answered := filepath.Join(folder, "answered")
	require.NoError(t, exectest.Held(folder, "systemd-run", ": > '"+answered+"'; printf '$'"))

	_, err := platformHooks{systemdRun: filepath.Join(folder, "systemd-run")}.probe(exectest.CancelOnStart(t.Context(), folder), false)

	require.Error(t, err)
	assert.NoFileExists(t, answered, "the cancel did not end the program")
}
