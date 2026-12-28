package flow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// canceled says whether job n on the machine was canceled.
func (g *machineGate) canceled(n int) bool {
	g.machine.Mu.Lock()
	defer g.machine.Mu.Unlock()

	return g.machine.Files[stateFolderOnMachine+"/"+g.units[n]+".canceled"]
}

// cancelOnHost ends job n as canceled on the machine itself, with no cancel of the run.
func (g *machineGate) cancelOnHost(n int) {
	g.machine.Mu.Lock()
	defer g.machine.Mu.Unlock()

	g.machine.Files[stateFolderOnMachine+"/"+g.units[n]+".canceled"] = true
	g.machine.Units[g.units[n]].Vanished = true
}

// goesOn resumes the run, ends job n of its gate green, and requires that the run then succeeds.
func (g *machineGate) goesOn(t *testing.T, engine *Engine, client *Client, n int) {
	t.Helper()

	handle := resumeRun(t, engine, client)
	waitOn(t, condition(func() bool { return g.jobs() == n+1 }))
	g.finish(n)

	_, err := resultOfHandle(t, engine.ctx, handle)
	require.NoError(t, err, "the gate runs again on the build host and the run goes on")
	require.Equal(t, n+1, g.jobs())
}

func TestLostClaim_AGateOnABuildHostRunsAgainAfterAResume(t *testing.T) {
	t.Parallel()

	onLosses(t, func(t *testing.T, on func(*harness), lose func(*harness, *leaseClock)) {
		t.Helper()

		gate := newMachineGate(t)
		h := newHarness(t)
		on(h)
		h.hosts, h.facts = &upHosts{started: true}, lostFacts(time.Hour)
		engine, clk := lostEngine(t, h, gate)
		run := runInBackground2(engine, writeFlow(t, bodyFlow(stopGateBody)))

		gate.awaitPoll(t, run, 0)
		lose(h, clk)
		h.tick(t)
		endsLost(t, engine, run)
		h.tick(t)
		waitOn(t, condition(gate.stopped))
		h.beats.fail("", "", nil)

		gate.goesOn(t, engine, h.client(t, testVersion), 1)
	})
}

func TestGateAgain_EachResumeAfterACancelStartsANewJobOnTheBuildHost(t *testing.T) {
	t.Parallel()

	onStores(t, "canceled twice", 1, func(t *testing.T, on func(*harness)) {
		t.Helper()

		gate := newMachineGate(t)
		h := newHarness(t)
		on(h)
		h.hosts, h.facts = &upHosts{started: true}, lostFacts(time.Hour)
		engine := nextEngine(t, h, gate)
		client := h.client(t, testVersion)
		run := runInBackground2(engine, writeFlow(t, bodyFlow(stopGateBody)))

		gate.awaitPoll(t, run, 0)
		require.NoError(t, client.Cancel(testItem))
		h.tick(t)
		require.Error(t, receive(t, run).err)
		waitOn(t, condition(gate.stopped))

		handle := resumeRun(t, engine, client)
		waitOn(t, condition(func() bool { return gate.polls(1) > 0 }))
		require.NoError(t, client.Cancel(testItem))
		h.tick(t)

		_, err := resultOfHandle(t, engine.ctx, handle)
		require.Error(t, err)
		waitOn(t, condition(func() bool { return gate.canceled(1) }))

		gate.goesOn(t, engine, client, 2)
	})
}

func TestGateAgain_AJobThatIsCanceledOnTheHostFailsTheGateAndStartsNoSecondJob(t *testing.T) {
	t.Parallel()

	gate := newMachineGate(t)
	_, engine := stopHarness(t, gate)
	run := runInBackground2(engine, writeFlow(t, bodyFlow(stopGateBody)))

	gate.awaitPoll(t, run, 0)
	gate.cancelOnHost(0)

	require.ErrorContains(t, receive(t, run).err, "the job was canceled on gpu-b")
	require.Equal(t, 1, gate.jobs())
}
