package flow

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

// harnessFile is the workflow file that the runs of the harness pin.
func harnessFile(h *harness) string {
	return filepath.Join(filepath.Dir(h.opts.StateDir), defaultFlowName)
}

func TestCheckStart_RefusesWhatAStartRefusesFromTheStore(t *testing.T) {
	t.Parallel()

	h, _, other := strandedHarness(t)
	client := h.client(t, testVersion)
	file := harnessFile(h)
	replace := RunOnOpen(workflow.OnOpenReplace)

	require.NoError(t, client.CheckStart(t.Context(), testItem, testProject, file, modeOff()), "the open run is joined")
	require.NoError(t, client.CheckStart(t.Context(), "13", testProject, file, modeOff()), "an item with no run starts one")
	require.NoError(t, client.CheckStart(t.Context(), testItem, testProject, file, modeOff(), replace), "the open run is replaced")
	require.ErrorIs(t, client.CheckStart(t.Context(), testItem, "other", file, modeOff()), errProjectConflict)
	require.ErrorIs(t, client.CheckStart(t.Context(), testItem, "other", file, modeOff(), replace), errProjectConflict)
	require.ErrorContains(t, client.CheckStart(t.Context(), testItem, testProject, file+".gone", modeOff()), "gone")
	require.ErrorIs(t, client.CheckStart(t.Context(), testItem, testProject, file), errNoSandboxMode)

	expireLease(h) // the holder of the run is gone: its lease in the store has ended

	require.NoError(t, other.CheckStart(t.Context(), testItem, testProject, file, modeOff()), "the run can move to the other build")

	h.flowIs(t, waitFlow+"\n# edited\n")
	require.ErrorContains(t, other.CheckStart(t.Context(), testItem, testProject, file, modeOff()), "changed since the run started")

	stored, err := client.runWithID(testRun)
	require.NoError(t, err)
	assert.Equal(t, testVersion, buildVersion(stored.Status.ApplicationVersion), "the check moves nothing")
	assert.False(t, stored.terminal(), "the check cancels nothing")
}

func TestCheckStart_RefusesAFailedRun(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, waitFlow)
	ranToTheEnd(`fail("the work is bad")`, true)(t, h)
	client := h.client(t, testVersion)

	require.ErrorIs(t, client.CheckStart(t.Context(), testItem, testProject, harnessFile(h), modeOff()), errRunFailed)
}

func TestCheckStart_AStoreThatCannotBeReadRefusesTheStart(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, waitFlow)

	opts := h.opts
	opts.Version = testVersion
	client, err := OpenClient(t.Context(), opts, ReleaseDeps{})
	require.NoError(t, err)
	require.NoError(t, client.Close())

	require.ErrorContains(t, client.CheckStart(t.Context(), testItem, testProject, harnessFile(h), modeOff()), "list the runs of item")
}

// A step that the exit of the engine cuts is no failure: the run stays open and runs it again.
func TestProgress_AStepThatTheExitOfTheEngineCutIsNoFailure(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	var out safeBuffer

	h.opts.Progress = &out

	interrupted(t, h, askingFlow(t))

	assert.Contains(t, out.String(), testRun+" step wait:ask started")
	assert.NotContains(t, out.String(), "failed after")
}
