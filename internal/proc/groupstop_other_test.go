//go:build !linux

package proc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStartTime_AHangupOfTheGroupDoesNotEndPs(t *testing.T) { //nolint:paralleltest // the copy sets PATH
	underAGroupStop(t, "ps", "echo started-then", func(t *testing.T, program string) {
		t.Setenv("PATH", filepath.Dir(program)+":/usr/bin:/bin")

		started, err := StartTime(t.Context(), os.Getpid())

		require.NoError(t, err)
		assert.Equal(t, "started-then", started)
	})
}

func TestCountByPs_AHangupOfTheGroupDoesNotEndPs(t *testing.T) {
	t.Parallel()

	underAGroupStop(t, "ps", "echo 1", func(t *testing.T, program string) {
		count, err := countByPs(program, os.Getuid())

		require.NoError(t, err)
		assert.Equal(t, 1, count)
	})
}
