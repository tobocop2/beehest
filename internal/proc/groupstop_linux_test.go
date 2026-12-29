package proc

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProbe_AHangupOfTheGroupDoesNotEndSystemdRun(t *testing.T) {
	t.Parallel()

	underAGroupStop(t, "systemd-run", "printf '$'", func(t *testing.T, program string) {
		expands, err := platformHooks{systemdRun: program}.probe(t.Context(), false)

		require.NoError(t, err)
		require.True(t, expands)
	})
}

func TestStopScope_AHangupOfTheGroupDoesNotEndSystemctl(t *testing.T) {
	t.Parallel()

	underAGroupStop(t, "systemctl", "exit 0", func(t *testing.T, program string) {
		require.NoError(t, platformHooks{systemctl: program}.stopScope(t.Context(), "beehest-test"))
	})
}
