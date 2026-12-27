package host_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

func TestGuardedJob_AFolderAndAUnitWithShellTextRunNothing(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock is not on PATH")
	}

	for name, slot := range map[string]model.Slot{
		"beside others":  {Class: "bench", Count: 1},
		"no slot":        {},
		"the whole host": {Class: "bench", Count: 1, Whole: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			state := filepath.Join(dir, `it's $(touch hit) "x"`)
			unit := "u'; touch hit; '$(touch hit)\n`touch hit`"

			cmd := shell(t, host.GuardedJob{Slot: slot, State: state, Unit: unit, Command: "echo ran"}.Script())
			cmd.Dir = dir

			out, err := cmd.CombinedOutput()
			require.NoError(t, err, string(out))
			assert.Equal(t, "ran\n", string(out), "a job that waits for nothing prints nothing of its own")
			assert.NoFileExists(t, filepath.Join(dir, "hit"))

			for _, lock := range []string{host.TurnLock, host.WholeLock} {
				text, err := os.ReadFile(filepath.Join(state, host.SlotsFolder, lock)) //nolint:gosec // the path is inside the temporary folder of the test
				require.NoError(t, err)

				want := ""
				if slot.Whole {
					want = unit + "\n"
				}

				assert.Equal(t, want, string(text), lock)
			}
		})
	}
}

func TestGuardedJob_EachReasonOfTheWaitIsSaidOnce(t *testing.T) {
	t.Parallel()

	r := newAdmitRun(t, host.Admission{})
	require.NoError(t, os.WriteFile(filepath.Join(r.dir, host.DrainMarker), nil, 0o600))
	_, out := r.launch()

	says := func() string {
		text, err := os.ReadFile(out) //nolint:gosec // the path is inside the temporary folder of the test
		require.NoError(t, err)

		return string(text)
	}

	r.requireHeldBack()
	assert.Equal(t, "waiting for the end of the drain of this host\n", says())

	require.NoError(t, os.Remove(filepath.Join(r.dir, host.DrainMarker)))
	r.requireStarts()
	assert.Equal(t, "waiting for the end of the drain of this host\n", says())
}
