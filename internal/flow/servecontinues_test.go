package flow

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func servingHarness(t *testing.T) (*harness, *Client) {
	t.Helper()

	harness := newHarness(t)
	harness.opts.Mode = ModeServe

	return harness, harness.client(t, testVersion)
}

func TestServeContinues_AServeRunsAResumedRunThatFailedWithNoBeehestRun(t *testing.T) {
	t.Parallel()

	harness, client := servingHarness(t)
	harness.agents.err = errFake
	harness.engine(t)

	_, err := client.JoinRun(t.Context(), testItem, testProject, filepath.Join(filepath.Dir(harness.opts.StateDir), defaultFlowName), modeOff())
	require.Error(t, err)
	assert.True(t, client.ServeContinues())

	harness.agents.mu.Lock()
	harness.agents.err = nil
	harness.agents.mu.Unlock()

	require.NoError(t, client.Resume(testItem))

	waitOn(t, waiting[struct{}]{what: "the serve to finish the resumed run", run: runOfClient(t, client), read: func() (struct{}, bool, error) {
		rows, err := client.Status()

		return struct{}{}, err == nil && rows[0].State == runDone, nil
	}})
}

func TestServeContinues_OnlyALiveServeOfThisBuildContinuesARun(t *testing.T) {
	t.Parallel()

	harness, client := servingHarness(t)
	assert.False(t, client.ServeContinues(), "no engine holds the state folder")

	harness.engine(t)
	assert.True(t, client.ServeContinues())
	assert.False(t, harness.client(t, "v-other").ServeContinues(), "a serve takes up only runs of its own build")

	run := newHarness(t)
	run.engine(t)
	assert.False(t, run.client(t, testVersion).ServeContinues(), "a beehest run ends when its own item ends")
}
