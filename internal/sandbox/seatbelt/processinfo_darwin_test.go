//go:build darwin

package seatbelt

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/contract"
)

// heldVariable is the variable that the parent of the probe holds in the process information test, and heldValue is its made-up value.
const (
	heldVariable = "TEST_HELD_BY_THE_PARENT"
	heldValue    = "made-up-value-of-the-parent"
)

// parentHolds says whether the arguments and the environment of the parent process, as the kernel gives them, hold value: "ok" when they do, "absent" when
// they do not, and "refused" when the kernel does not give them. It prints nothing of what it reads.
func parentHolds(value string) string {
	read, err := unix.SysctlRaw("kern.procargs2", os.Getppid())
	if err == nil && !bytes.Contains(read, []byte(value)) {
		return "absent"
	}

	return contract.Verdict(err)
}

// TestEnforcer_ACommandReadsNoVariableOfItsParent starts itself as a process that holds the variable from its start, because the kernel gives the environment
// that a process started with. That process then runs the probe with no sandbox and under the profile.
func TestEnforcer_ACommandReadsNoVariableOfItsParent(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	require.NoError(t, err)

	if os.Getenv(heldVariable) == "" { //nolint:forbidigo // the test starts itself as the process that holds this variable
		holder := exec.CommandContext(t.Context(), self, "-test.v", "-test.run=^"+t.Name()+"$") //nolint:gosec // the test binary runs itself
		holder.Env = append(holder.Environ(), heldVariable+"="+heldValue)

		out, err := holder.CombinedOutput()
		require.NoError(t, err, string(out))
		require.Contains(t, string(out), "--- PASS: "+t.Name())

		return
	}

	const step = "parent:" + heldValue

	control, err := exec.CommandContext(t.Context(), self, contract.ProbeArg, step).Output() //nolint:gosec // the test binary runs itself
	require.NoError(t, err)
	require.Equal(t, step+"=ok", strings.TrimSpace(string(control)), "control: with no sandbox the probe finds the value")

	assert.Equal(t, step+"=refused", probeUnder(t, sandbox.Plan{}, "", step))
}
