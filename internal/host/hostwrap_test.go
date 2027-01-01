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

// letters are letters of two, three and four bytes that dash 0.5.13 changes in the C locale outside an argument.
const letters = "ü ł € 語 𝄞"

// inShell is the script under the shell of that name in the C locale. The test is skipped when this machine lacks the shell.
func inShell(t *testing.T, name, script string) *exec.Cmd {
	t.Helper()

	if _, err := exec.LookPath(name); err != nil {
		t.Skip(name + " is not on PATH")
	}

	return exec.CommandContext(t.Context(), "env", "LC_ALL=C", name, "-c", script) //nolint:gosec // the test runs the script that Script builds, under a real shell
}

func TestGuardedJob_AStateFolderWithLettersKeepsItsNameInEachShell(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock is not on PATH")
	}

	for _, name := range []string{"dash", "bash"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			state := filepath.Join(t.TempDir(), letters)
			require.NoError(t, os.Mkdir(state, 0o700))

			drain := filepath.Join(state, host.DrainMarker)
			require.NoError(t, os.WriteFile(drain, nil, 0o600))

			// The command that a waiting job runs between two tries ends the drain, and first keeps the marker of the wait.
			command := "sleep() { mv " + model.ShellQuote(filepath.Join(state, "u"+host.WaitingSuffix)) + " " + model.ShellQuote(filepath.Join(state, "waited")) + "; rm -f " + model.ShellQuote(drain) + "; }\n"
			script := command + host.GuardedJob{State: state, Unit: "u", Command: "echo ran"}.Script()

			out, err := inShell(t, name, script).CombinedOutput()
			require.NoError(t, err, string(out))
			assert.Equal(t, "waiting for the end of the drain of this host\nran\n", string(out))
			assert.FileExists(t, filepath.Join(state, "waited"))
			assert.FileExists(t, filepath.Join(state, host.SlotsFolder, host.TurnLock))
			assert.FileExists(t, filepath.Join(state, host.SlotsFolder, host.WholeLock))
		})
	}
}

func TestGuardedJob_ADrainMarkerThatIsALinkToNothingHoldsTheJobBack(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock is not on PATH")
	}

	state := t.TempDir()
	drain := filepath.Join(state, host.DrainMarker)
	require.NoError(t, os.Symlink(filepath.Join(state, "nowhere"), drain))

	// The command that a waiting job runs between two tries ends the drain.
	command := "sleep() { rm -f " + model.ShellQuote(drain) + "; }\n"

	out, err := inShell(t, "sh", command+host.GuardedJob{State: state, Unit: "u", Command: "echo ran"}.Script()).CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Equal(t, "waiting for the end of the drain of this host\nran\n", string(out))
}

func TestGuardedJob_AWholeHostJobNamesItselfInBothLocksOfAFolderWithLetters(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock is not on PATH")
	}

	for _, name := range []string{"dash", "bash"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			state := filepath.Join(t.TempDir(), letters)
			job := host.GuardedJob{Slot: model.Slot{Class: "bench", Count: 1, Whole: true}, State: state, Unit: "u", Command: "true"}

			// Only the two locks count here: the lock of the slot comes after them.
			out, err := inShell(t, name, job.Script()).CombinedOutput()
			t.Logf("%v: %s", err, out)

			for _, lock := range []string{host.TurnLock, host.WholeLock} {
				text, err := os.ReadFile(filepath.Join(state, host.SlotsFolder, lock)) //nolint:gosec // the path is inside the temporary folder of the test
				require.NoError(t, err)
				assert.Equal(t, "u\n", string(text), lock)
			}
		})
	}
}

func TestGuardedJob_AWholeHostJobThatWaitsForItsSlotNamesTheSlot(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock is not on PATH")
	}

	state := t.TempDir()
	job := host.GuardedJob{Slot: model.Slot{Class: "bench", Count: 1, Whole: true}, State: state, Unit: "u", Command: "true"}

	// The two locks of the host are free and the slot is not. The wait between two tries ends the script.
	prelude := "flock() { [ \"$2\" != 9 ]; }\nsleep() { exit 0; }\n"

	out, err := inShell(t, "sh", prelude+job.Script()).CombinedOutput()
	require.NoError(t, err, string(out))

	marker, err := os.ReadFile(filepath.Join(state, "u"+host.WaitingSuffix)) //nolint:gosec // the path is inside the temporary folder of the test
	require.NoError(t, err)
	assert.Contains(t, string(marker), host.WaitsForSlot+" bench")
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
