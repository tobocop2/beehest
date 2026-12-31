//go:build !linux

package flow

import (
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// Outside Linux the start time comes from ps, which can hang.
func TestGroups_AKillEndsWhenPsDoesNotAnswer(t *testing.T) {
	g := newGroups(t)
	pid := startSleeper(t)
	require.NoError(t, g.add(t.Context(), &attempt{id: "a"}, pid, ""))

	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "ps"), "#!/bin/sh\nexec /bin/sleep 60\n"))
	t.Setenv("PATH", bin)

	ended := inBackground(func() {
		_, err := g.killAll(t.Context())
		assert.NoError(t, err)
	})

	select {
	case <-ended:
	case <-time.After(soonBound):
		require.Fail(t, "the stop of the engine waits for a ps that hangs")
	}

	requireStayAlive(t, "nothing proves the group while ps gives no start time", pid)
	require.Len(t, g.rows, 1, "the record of a process that nothing proves stays")
	assert.Nil(t, g.rows[0].attempt)
}

// A process with no start time can be the agent that an earlier engine left, or another program. It holds the item, and no text says that the agent runs.
func TestPhase_ALeftProcessWithNoStartTimeHoldsItsItemAndIsNotCalledRunning(t *testing.T) {
	ctx, engine, shown := itemWaiter(t)
	pid := startSleeper(t)
	engine.procs.rows = []groupRow{leftRow(t, pid)}

	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "ps"), "#!/bin/sh\nexit 1\n"))
	t.Setenv("PATH", bin)

	_, err := engine.takeAgentSlot(ctx, PhaseInput{Project: testProject, Item: "21", Run: "item-21-r1"})

	require.ErrorIs(t, err, errProgramRuns)
	require.ErrorContains(t, err, "process "+strconv.Itoa(pid)+" can be an agent of item 21 that an earlier start of beehest left, and beehest cannot read its start time")
	assert.NotContains(t, err.Error(), "still runs")
	assert.Contains(t, shown.String(), "beehest cannot read its start time")
	assert.NotContains(t, shown.String(), "still runs")
	assert.True(t, alive(pid), "the wait stops nothing")
}
