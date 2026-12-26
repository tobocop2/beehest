package cli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const openPassID = "round-integration-s1-r1-p1"

func TestRun_AReplaceOfAnItemWithAnOpenPassNamesThePass(t *testing.T) {
	t.Parallel()

	for _, running := range []bool{false, true} {
		rig := newRig(t)
		rig.steering.running = running
		rig.steering.pinned = "/work/flow.star"
		rig.steering.openID = openPassID
		rig.steering.openPass = true

		code, stdout, stderr := rig.execute(t.Context(), "run", "12", "--on-open", "replace")

		require.Equal(t, 0, code, stderr)
		assert.Equal(t, []string{openPassID}, append(rig.steering.joinedContinues, rig.runner.continues...), "an engine runs: %t. The start names the pass", running)
		assert.NotContains(t, stdout, "replaces its open run", "the pass is joined, so nothing is replaced")
	}
}

func TestRun_AReplaceOfAnOpenRunThatIsNoPassStillNamesNone(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.pinned = "/work/flow.star"
	rig.steering.openID = "item-12-r1"

	code, _, stderr := rig.execute(t.Context(), "run", "12", "--on-open", "replace")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, []string{""}, rig.runner.continues, "a replace of a run that is no pass cancels it")
}

func TestRun_TheHelpSaysACapWaitDoesNotSeeANewRunner(t *testing.T) {
	t.Parallel()

	code, stdout, stderr := newRig(t).bare(t, "run", "--help")

	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "A run that waits on a usage cap does not read the pool again before the reset, so a new runner or a raised cap needs beehest cancel --run <run id> and a new run.")
}

func TestRun_TheHelpSaysAReplaceJoinsAnOpenPass(t *testing.T) {
	t.Parallel()

	code, stdout, stderr := newRig(t).bare(t, "run", "--help")

	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "has an open pass is the exception: the command joins the pass")
	assert.Contains(t, stdout, "An open pass is again the exception: the start joins it.", "with a window too")
	assert.Contains(t, stdout, "A later pass of the round runs on, and a new beehest run <item> joins it.")
}
