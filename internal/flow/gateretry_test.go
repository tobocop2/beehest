package flow

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
)

// faultyGate is the gate over the fake machine with a fault between the host and the record of the gate.
type faultyGate struct {
	*machineGate

	// loseAnswer makes the next Submit start its job and then fail, as a link that drops before the answer does.
	loseAnswer atomic.Bool
	// breakWait makes the next Run fail while the job goes on.
	breakWait atomic.Bool
	waits     atomic.Int32
}

func (g *faultyGate) Submit(ctx context.Context, project, item, cluster, base, pinBase, baseSHA string, slot model.Slot) (GateJob, error) {
	job, err := g.machineGate.Submit(ctx, project, item, cluster, base, pinBase, baseSHA, slot)
	if err == nil && g.loseAnswer.CompareAndSwap(true, false) {
		return GateJob{}, errFake
	}

	return job, err
}

func (g *faultyGate) Run(ctx context.Context, project, item, cluster string, job GateJob) (GateResult, error) {
	g.waits.Add(1)

	if g.breakWait.CompareAndSwap(true, false) {
		return GateResult{}, errFake
	}

	return g.machineGate.Run(ctx, project, item, cluster, job)
}

// breakReads makes each read of the state fail with err, or succeed when err is nil.
func (a *absentHosts) breakReads(err error) {
	a.smu.Lock()
	defer a.smu.Unlock()

	a.unreadable = err
}

// plan changes the fake machine under its lock.
func (g *machineGate) plan(change func(*sshtest.Machine)) {
	g.machine.Mu.Lock()
	defer g.machine.Mu.Unlock()

	change(g.machine)
}

// goOffline and goOnline cut and restore the link to the fake machine.
func goOffline(m *sshtest.Machine) { m.Offline = true }
func goOnline(m *sshtest.Machine)  { m.Offline = false }

// retryRig is a run over a gate on the fake machine, with an engine and a client.
type retryRig struct {
	h      *harness
	gate   *faultyGate
	engine *Engine
	client *Client
	file   string
}

func newRetryRig(t *testing.T, on func(*harness)) *retryRig {
	t.Helper()

	r := &retryRig{h: newHarness(t), gate: &faultyGate{machineGate: newMachineGate(t)}, file: writeFlow(t, bodyFlow(stopGateBody))}
	r.h.hosts, r.h.facts = &upHosts{started: true}, lostFacts(time.Hour)
	on(r.h)
	r.engine, r.client = nextEngine(t, r.h, r.gate), r.h.client(t, testVersion)

	return r
}

// run runs the item to its end.
func (r *retryRig) run() error {
	_, err := r.engine.RunFile(testItem, testProject, r.file, modeOff())

	return err
}

func TestGateRetry_AGateThatCouldNotStartStartsOnTheResumeAfterTheRepair(t *testing.T) {
	t.Parallel()

	for name, fault := range map[string]struct{ breaks, repairs func(*sshtest.Machine) }{
		"no connection":       {goOffline, goOnline},
		"the host refuses":    {func(m *sshtest.Machine) { m.Broken = true }, func(m *sshtest.Machine) { m.Broken = false }},
		"no program to start": {func(m *sshtest.Machine) { m.Fail = map[string]int{"systemd-run": 127} }, func(m *sshtest.Machine) { m.Fail = nil }},
	} {
		onStores(t, name, 1, func(t *testing.T, on func(*harness)) {
			t.Helper()

			r := newRetryRig(t, on)
			r.gate.plan(fault.breaks)

			require.ErrorContains(t, r.run(), `gate "check" could not run: `)
			require.EqualValues(t, 1, r.gate.submits.Load(), "control: the gate asked the host once")

			_, err := resumeAndJoin(t, r.engine, r.client)
			require.ErrorContains(t, err, `gate "check" could not run: `)
			require.EqualValues(t, 2, r.gate.submits.Load(), "a resume asks the host once more, and the run has no loop")
			require.Zero(t, r.gate.jobs())

			r.gate.plan(fault.repairs)
			r.gate.goesOn(t, r.engine, r.client, 0)
			assert.EqualValues(t, 3, r.gate.submits.Load())
		})
	}
}

func TestGateRetry_AGateWhoseHostCouldNotBeReadReadsItAgainOnTheResume(t *testing.T) {
	t.Parallel()

	hosts := newAbsentHosts(false)
	hosts.breakReads(errFake)
	r := newRetryRig(t, func(h *harness) { h.hosts = hosts })

	require.ErrorContains(t, r.run(), errFake.Error())
	require.Equal(t, 1, hosts.read())

	_, err := resumeAndJoin(t, r.engine, r.client)
	require.ErrorContains(t, err, errFake.Error())
	require.Equal(t, 2, hosts.read(), "a resume reads the host once more, and the run has no loop")
	require.Zero(t, r.gate.submits.Load())

	hosts.breakReads(nil)
	r.gate.goesOn(t, r.engine, r.client, 0)
	assert.EqualValues(t, 1, r.gate.submits.Load())
}

func TestGateRetry_AResumeWithNoEngineStartsTheGateInTheNextRun(t *testing.T) {
	t.Parallel()

	r := newRetryRig(t, func(*harness) {})
	r.gate.plan(goOffline)
	require.Error(t, r.run())
	require.NoError(t, r.engine.Shutdown(t.Context()))
	require.NoError(t, r.client.Resume(testItem))
	r.gate.plan(goOnline)

	next := runInBackground2(nextEngine(t, r.h, r.gate), r.file)
	r.gate.awaitPoll(t, next, 0)
	r.gate.finish(0)

	require.NoError(t, receive(t, next).err)
	assert.Equal(t, 1, r.gate.jobs())
}

func TestGateRetry_ARunThatWasCanceledAfterItFailedStartsTheGateOnTheResume(t *testing.T) {
	t.Parallel()

	r := newRetryRig(t, func(*harness) {})
	r.gate.plan(goOffline)
	require.Error(t, r.run())
	require.NoError(t, r.client.Cancel(testItem))
	r.gate.plan(goOnline)

	r.gate.goesOn(t, r.engine, r.client, 0)
}

func TestGateRetry_AResumeFindsTheJobThatTheHostHolds(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		fault   func(*faultyGate)
		submits int32
	}{
		"the answer of the submit is lost": {func(g *faultyGate) { g.loseAnswer.Store(true) }, 2},
		"the wait for the job fails":       {func(g *faultyGate) { g.breakWait.Store(true) }, 1},
	} {
		onStores(t, name, 1, func(t *testing.T, on func(*harness)) {
			t.Helper()

			r := newRetryRig(t, on)
			test.fault(r.gate)

			require.ErrorContains(t, r.run(), errFake.Error())
			require.Equal(t, 1, r.gate.jobs(), "control: the host holds the job")

			r.gate.goesOn(t, r.engine, r.client, 0)
			assert.Equal(t, test.submits, r.gate.submits.Load())
		})
	}
}

func TestGateRetry_AKillBetweenTheSubmitAndItsRecordGivesOneJobAfterTheResume(t *testing.T) {
	t.Parallel()

	onStores(t, "killed", 1, func(t *testing.T, on func(*harness)) {
		t.Helper()

		r := newRetryRig(t, on)
		r.gate.cut.Store(true)

		run := runInBackground2(r.engine, r.file)
		waitOn(t, condition(func() bool { return r.gate.jobs() == 1 }))
		require.NoError(t, r.engine.Shutdown(t.Context()))
		require.Error(t, receive(t, run).err)

		r.gate.plan(goOffline)
		r.engine = nextEngine(t, r.h, r.gate)
		require.ErrorContains(t, r.run(), `gate "check" could not run: `, "the next engine cannot ask the host for the job")

		r.gate.plan(goOnline)
		r.gate.goesOn(t, r.engine, r.client, 0)
		assert.EqualValues(t, 1, r.gate.waits.Load(), "one wait gives the one result")
	})
}

func TestGateRetry_AResumeAfterAStopOfTheJobOnTheHostStartsOneNewJob(t *testing.T) {
	t.Parallel()

	onStores(t, "stopped", 1, func(t *testing.T, on func(*harness)) {
		t.Helper()

		r := newRetryRig(t, on)
		run := runInBackground2(r.engine, r.file)

		r.gate.awaitPoll(t, run, 0)
		r.gate.cancelOnHost(0)
		require.ErrorContains(t, receive(t, run).err, "the job was canceled on gpu-b")
		require.Equal(t, 1, r.gate.jobs(), "the run itself starts no second job")

		r.gate.goesOn(t, r.engine, r.client, 1)
	})
}

func TestGateRetry_ARedResultGetsNoSecondTry(t *testing.T) {
	t.Parallel()

	onStores(t, "red", 1, func(t *testing.T, on func(*harness)) {
		t.Helper()

		r := newRetryRig(t, on)
		run := runInBackground2(r.engine, r.file)

		r.gate.awaitPoll(t, run, 0)
		r.gate.fail(0)
		require.ErrorContains(t, receive(t, run).err, "GATE passed=False")

		_, err := resumeAndJoin(t, r.engine, r.client)

		require.ErrorContains(t, err, "GATE passed=False")
		assert.EqualValues(t, 1, r.gate.submits.Load())
		assert.EqualValues(t, 1, r.gate.waits.Load(), "the resume reads the record and not the host")
	})
}

func TestGateRetry_AProgramGateThatGaveNoExitCodeRunsAgainAndARedOneDoesNot(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		program *countedRun
		runs    int
	}{
		"no exit code": {&countedRun{err: errFake}, 2},
		"red":          {&countedRun{out: CommandOutput{RC: 1}}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			engine := h.engineWith(t, func(e *Engine) { e.deps.Commands = test.program })
			file := writeFlow(t, bodyFlow("g = gate(name = \"check\", run = [\"make\"])\nif not g.passed:\n    fail(\"RED\")\n"))

			_, err := engine.RunFile(testItem, testProject, file, modeOff())
			require.Error(t, err)
			require.Equal(t, 1, test.program.runs)

			_, err = resumeAndJoin(t, engine, h.client(t, testVersion))

			require.Error(t, err)
			assert.Equal(t, test.runs, test.program.runs)
		})
	}
}
