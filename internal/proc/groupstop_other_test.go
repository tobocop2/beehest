//go:build !linux

package proc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

func TestStartTime_AHangupOfTheGroupDoesNotEndPs(t *testing.T) {
	underAGroupStop(t, "ps", "echo started-then", func(t *testing.T, program string) {
		t.Helper()

		t.Setenv("PATH", filepath.Dir(program)+":/usr/bin:/bin")

		started, err := StartTime(t.Context(), os.Getpid())

		require.NoError(t, err)
		assert.Equal(t, "started-then", started)
	})
}

func TestCountByPs_AHangupOfTheGroupDoesNotEndPs(t *testing.T) {
	t.Parallel()

	underAGroupStop(t, "ps", "echo 1", func(t *testing.T, program string) {
		t.Helper()

		count, err := countByPs(t.Context(), program, os.Getuid())

		require.NoError(t, err)
		assert.Equal(t, 1, count)
	})
}

func TestStartTime_ACancelEndsPs(t *testing.T) {
	folder := t.TempDir()
	answered := filepath.Join(folder, "answered")
	require.NoError(t, exectest.Held(folder, "ps", ": > '"+answered+"'; echo started-then"))
	t.Setenv("PATH", folder+":/usr/bin:/bin")

	_, err := StartTime(exectest.CancelOnStart(t.Context(), folder), os.Getpid())

	require.ErrorIs(t, err, ErrNoProcess)
	assert.NoFileExists(t, answered, "the cancel did not end the program")
}

func TestCountByPs_ACancelEndsPs(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	answered := filepath.Join(folder, "answered")
	require.NoError(t, exectest.Held(folder, "ps", ": > '"+answered+"'; echo 1"))

	_, err := countByPs(exectest.CancelOnStart(t.Context(), folder), filepath.Join(folder, "ps"), os.Getuid())

	require.Error(t, err)
	assert.NoFileExists(t, answered, "the cancel did not end the program")
}
