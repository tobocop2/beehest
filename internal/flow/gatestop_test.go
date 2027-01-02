package flow

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/jobwait"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// stopGateBody starts the host gpu-b, runs the gate there and fails when the gate is not a pass.
const stopGateBody = `host_up(name = "start", host = "gpu-b")
g = gate(name = "check")
if not g.passed:
    fail("GATE passed=%s report=%s" % (g.passed, g.report))
`

// stopGateHead is the commit that the gate of the stop tests judges.
const stopGateHead = "1111111111111111111111111111111111111111"

// machineGate is the real gate over an ssh host on a fake machine. Each of its jobs runs until the test calls finish.
type machineGate struct {
	cleanTree

	gate    gatepkg.Gate
	machine *sshtest.Machine
	submits atomic.Int32
	// head is the commit that the gate judges.
	head atomic.Value
	// command is the gate command of the project, or make check when the test sets none.
	command atomic.Value
	// cut makes the next Submit start its job and then wait for the end of its context, as a stop in the middle of the call does.
	cut atomic.Bool
	// units holds the names of the jobs on the machine in the order that they started, under the lock of the machine.
	units []string
}

func (g *machineGate) request() gatepkg.Request {
	command, _ := g.command.Load().(string) //nolint:errcheck // the field is empty until the test sets it

	return gatepkg.Request{Project: model.Project{Name: testProject, Gate: cmp.Or(command, "make check"), BuildHost: "gpu-b"}, Dir: "/w", CloneURL: "https://example.com/r.git"}
}

func (g *machineGate) Key(ctx context.Context, _, _, _, _, _ string) (GateKey, error) {
	key, err := g.gate.Key(ctx, g.request())

	return GateKey{ID: key.ID, Head: key.Head, Tree: key.Tree}, err
}

func (g *machineGate) Submit(ctx context.Context, _, _, _, _, _, _ string, _ model.Slot) (GateJob, error) {
	g.submits.Add(1)

	request := g.request()
	request.JobKey = host.JobKey(ctx)

	job, err := g.gate.Submit(ctx, request)
	if err != nil {
		return GateJob{}, err
	}

	g.takeUnits()

	if g.cut.CompareAndSwap(true, false) {
		<-ctx.Done()

		return GateJob{}, ctx.Err()
	}

	return GateJob{ID: string(job.ID), Head: job.Head, Plan: job.Plan}, nil
}

// takeUnits lists the job that the machine started last and makes it run until finish.
func (g *machineGate) takeUnits() {
	g.machine.Mu.Lock()
	defer g.machine.Mu.Unlock()

	for name, unit := range g.machine.Units {
		if !slices.Contains(g.units, name) {
			g.units = append(g.units, name)
			unit.Live = math.MaxInt
		}
	}
}

func (g *machineGate) Run(ctx context.Context, _, _, _ string, job GateJob) (GateResult, error) {
	request := g.request()
	request.Resume, request.ResumeHead, request.Plan = model.JobID(job.ID), job.Head, job.Plan

	result, err := g.gate.Run(ctx, request)

	steps := make([]GateStep, 0, len(result.Steps))
	for _, step := range result.Steps {
		steps = append(steps, GateStep{Name: step.Name, Status: string(step.Status)})
	}

	return GateResult{Passed: result.Passed, Report: result.Report, Head: result.Head, Tree: result.Tree, Steps: steps}, err
}

// jobs is the number of jobs that the machine started.
func (g *machineGate) jobs() int {
	g.machine.Mu.Lock()
	defer g.machine.Mu.Unlock()

	return len(g.units)
}

// polls is how often the state of job n was read. It is 0 for a job that has not started.
func (g *machineGate) polls(n int) int {
	g.machine.Mu.Lock()
	defer g.machine.Mu.Unlock()

	if n >= len(g.units) {
		return 0
	}

	return g.machine.Units[g.units[n]].Polls
}

// awaitPoll waits until the gate of run reads its running job n again. It fails the test when the run ends first.
func (g *machineGate) awaitPoll(t *testing.T, run <-chan runOutcome, n int) {
	t.Helper()

	before := g.polls(n)
	waitOn(t, condition(func() bool { return len(run) > 0 || g.polls(n) > before+1 }))

	if len(run) > 0 {
		require.FailNow(t, "the run ended before its gate waited for the job", "%v", receive(t, run).err)
	}
}

// finish ends job n on the machine with success, unless something stopped it.
func (g *machineGate) finish(n int) {
	g.machine.Mu.Lock()
	defer g.machine.Mu.Unlock()

	g.machine.Units[g.units[n]].Live = 1
}

// fail ends job n on the machine with a red exit.
func (g *machineGate) fail(n int) {
	g.machine.Mu.Lock()
	defer g.machine.Mu.Unlock()

	g.machine.Units[g.units[n]].Raw = []string{sshtest.Failed}
}

// stopped tells whether the first job was stopped on the machine.
func (g *machineGate) stopped() bool {
	g.machine.Mu.Lock()
	defer g.machine.Mu.Unlock()

	return g.machine.Units[g.units[0]].Stopped || g.machine.Files[stateFolderOnMachine+"/"+g.units[0]+".canceled"]
}

// noRepos is the ssh runner of a machine with no repository in the folder of the job: the find of the bank scan lists nothing.
type noRepos struct{ proc.Runner }

func (r noRepos) Run(ctx context.Context, args []string) model.CommandResult {
	if strings.Contains(strings.Join(args, " "), "find") {
		return model.CommandResult{}
	}

	return r.Runner.Run(ctx, args)
}

// pollingHost returns the real ssh host over link, with a quick poll and the bank of its work.
func pollingHost(t *testing.T, link proc.Runner, bank func(context.Context) error) *ssh.Host {
	t.Helper()

	var jobs atomic.Int32

	clock := jobwait.Clock{Poll: time.Millisecond, Now: time.Now, Sleep: func(ctx context.Context, d time.Duration) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
			return nil
		}
	}}

	builder, err := ssh.New("gpu-b", model.HostConfig{
		Provider: ssh.Name, MaxRun: 2 * time.Hour, StaleMinutes: 20, PrivateRemote: "private",
		Block: model.NewBlock("test", []model.BlockEntry{
			model.TextEntry(ssh.BlockUser, "lane"), model.TextEntry(ssh.BlockWorkRoot, sshtest.Root+"/work"), model.TextEntry(ssh.BlockKnownHosts, model.KnownHostsStrict),
		}),
	}, link, ssh.WithClock(clock), ssh.WithBank(bank), ssh.WithNonce(func() string { return "n" + strconv.Itoa(int(jobs.Add(1))) }))
	require.NoError(t, err)

	return builder
}

// newMachineGate returns the real gate over a new fake machine, with a quick poll.
func newMachineGate(t *testing.T) *machineGate {
	t.Helper()

	machine := sshtest.New(hosttest.Working)
	builder := pollingHost(t, noRepos{machine.SSH()}, func(context.Context) error { return nil })
	shell := func(context.Context, string, string) (string, int) { return "", 0 }
	g := &machineGate{machine: machine}
	g.head.Store(stopGateHead)

	tree := func(context.Context, string) (gatepkg.State, error) {
		head, _ := g.head.Load().(string) //nolint:errcheck // the field holds a string from the start

		return gatepkg.State{Head: head, Clean: true}, nil
	}
	g.gate = gatepkg.New(shell, tree, func(model.Project) (gatepkg.Remote, error) { return builder, nil })

	return g
}

// stopHarness is a harness with a host that is up, and the engine over it that runs gate.
func stopHarness(t *testing.T, gate Gate) (*harness, *Engine) {
	t.Helper()

	h := newHarness(t)
	h.hosts, h.facts = &upHosts{started: true}, lostFacts(time.Hour)

	return h, h.engineWith(t, func(e *Engine) { e.deps.Gate = gate })
}

// nextEngine starts another engine over the state of the harness, with the same gate.
func nextEngine(t *testing.T, h *harness, gate Gate) *Engine {
	t.Helper()

	return h.engineWith(t, func(e *Engine) { e.deps.Gate = gate })
}

// stopIn stops the engine while the gate of run waits for its job n, and checks that the job goes on.
func stopIn(t *testing.T, engine *Engine, gate *machineGate, run <-chan runOutcome, n int) {
	t.Helper()

	gate.awaitPoll(t, run, n)
	require.NoError(t, engine.Shutdown(t.Context()))
	require.Error(t, receive(t, run).err, "the run ends its wait with the stop of the engine")
	assert.False(t, gate.stopped(), "the stop of the engine is no cancel: the job on the host goes on")
}

func TestGateStop_AStopOfTheEngineLeavesTheHostJobAndTheNextEngineWaitsForIt(t *testing.T) {
	t.Parallel()

	gate := newMachineGate(t)
	h, engine := stopHarness(t, gate)
	file := writeFlow(t, bodyFlow(stopGateBody))

	stopIn(t, engine, gate, runInBackground2(engine, file), 0)

	second := nextEngine(t, h, gate)
	stopIn(t, second, gate, runInBackground2(second, file), 0)

	gate.finish(0)

	_, err := nextEngine(t, h, gate).RunFile(testItem, testProject, file, modeOff())

	require.NoError(t, err, "the engine after two stops reads the verdict of the job that the first engine started")
	assert.EqualValues(t, 1, gate.submits.Load(), "the host gets one job")
}

func TestGateStop_AStopDuringTheStartOfTheJobGivesTheNextEngineTheSameJob(t *testing.T) {
	t.Parallel()

	gate := newMachineGate(t)
	gate.cut.Store(true)

	h, engine := stopHarness(t, gate)
	file := writeFlow(t, bodyFlow(stopGateBody))

	run := runInBackground2(engine, file)
	waitOn(t, condition(func() bool { return gate.jobs() == 1 }))
	require.NoError(t, engine.Shutdown(t.Context()))
	require.Error(t, receive(t, run).err)
	assert.False(t, gate.stopped())

	next := runInBackground2(nextEngine(t, h, gate), file)
	gate.awaitPoll(t, next, 0)
	gate.finish(0)

	require.NoError(t, receive(t, next).err)
	assert.EqualValues(t, 2, gate.submits.Load(), "the id of the job was not on record, so the next engine submits again")
	assert.Equal(t, 1, gate.jobs(), "the key of the call finds the job that runs")
}

func TestGateStop_ACancelByTheUserStopsTheHostJob(t *testing.T) {
	t.Parallel()

	gate := newMachineGate(t)
	h, engine := stopHarness(t, gate)

	run := runInBackground2(engine, writeFlow(t, bodyFlow(stopGateBody)))
	gate.awaitPoll(t, run, 0)
	require.NoError(t, h.client(t, testVersion).Cancel(testItem))
	h.tick(t)

	require.Error(t, receive(t, run).err)
	waitOn(t, condition(gate.stopped))
}

func TestGateStop_ANewRunAfterACancelWithNoEngineGetsAJobOfItsOwn(t *testing.T) {
	t.Parallel()

	gate := newMachineGate(t)
	h, engine := stopHarness(t, gate)
	hosts := &upHosts{started: true, proofs: []model.LostProof{answered()}}
	h.hosts = hosts
	file := writeFlow(t, bodyFlow(stopGateBody))

	stopIn(t, engine, gate, runInBackground2(engine, file), 0)
	require.NoError(t, h.client(t, testVersion).Cancel(testItem))

	run := runInBackground2(nextEngine(t, h, gate), file)
	gate.awaitPoll(t, run, 1)
	gate.finish(1)

	require.NoError(t, receive(t, run).err, "the verdict comes from the new job")
	assert.Equal(t, 2, gate.jobs())
	assert.Equal(t, 1, hosts.proofReads(), "no engine ran at the cancel, so the new run stops the old job")
}

func TestGateStop_ANewStateFolderNeverTakesTheVerdictOfAnotherHead(t *testing.T) {
	t.Parallel()

	gate := newMachineGate(t)
	file := writeFlow(t, bodyFlow(stopGateBody))
	_, engine := stopHarness(t, gate)

	stopIn(t, engine, gate, runInBackground2(engine, file), 0)
	gate.finish(0)
	gate.head.Store("2222222222222222222222222222222222222222")

	_, other := stopHarness(t, gate)
	run := runInBackground2(other, file)
	gate.awaitPoll(t, run, 1)
	gate.finish(1)

	require.NoError(t, receive(t, run).err)
	assert.Equal(t, 2, gate.jobs(), "the run has the same id and the same step, and its head gets a job of its own")
}

// secondGateBody runs the same gate again after a red one, as the review loop does when the owner answers "run the gate again".
const secondGateBody = `host_up(name = "start", host = "gpu-b")
red = gate(name = "check")
g = gate(name = "check")
if red.passed or not g.passed or red.head != g.head:
    fail("GATE first=%s second=%s" % (red.passed, g.passed))
`

func TestGateStop_ASecondGateAtTheCommitOfARedJobGetsAJobOfItsOwn(t *testing.T) {
	t.Parallel()

	gate := newMachineGate(t)
	_, engine := stopHarness(t, gate)

	run := runInBackground2(engine, writeFlow(t, bodyFlow(secondGateBody)))
	gate.awaitPoll(t, run, 0)
	gate.fail(0)
	gate.awaitPoll(t, run, 1)
	gate.finish(1)

	require.NoError(t, receive(t, run).err, "the second gate takes the verdict of its own job, not the red one on record")
	assert.Equal(t, 2, gate.jobs())
}

func TestGateStop_ACancelJustBeforeTheStopOfTheEngineStopsTheHostJob(t *testing.T) {
	t.Parallel()

	gate := newMachineGate(t)
	h, engine := stopHarness(t, gate)

	run := runInBackground2(engine, writeFlow(t, bodyFlow(stopGateBody)))
	gate.awaitPoll(t, run, 0)
	require.NoError(t, h.client(t, testVersion).Cancel(testItem))
	require.NoError(t, engine.Shutdown(t.Context()))

	require.Error(t, receive(t, run).err)
	assert.True(t, gate.stopped(), "no tick ran between the cancel and the stop, so the stop looks at the canceled runs")
}

func TestGateStop_ANewStateFolderNeverTakesTheVerdictOfAnotherCommand(t *testing.T) {
	t.Parallel()

	gate := newMachineGate(t)
	file := writeFlow(t, bodyFlow(stopGateBody))
	_, engine := stopHarness(t, gate)

	stopIn(t, engine, gate, runInBackground2(engine, file), 0)
	gate.finish(0)
	gate.command.Store("make other")

	_, other := stopHarness(t, gate)
	run := runInBackground2(other, file)
	gate.awaitPoll(t, run, 1)
	gate.finish(1)

	require.NoError(t, receive(t, run).err)
	assert.Equal(t, 2, gate.jobs(), "the run has the same id, step and head, and its command gets a job of its own")
}

func TestGateStop_AChangedCommandKeepsTheJobOnRecordAndTheVerdictOfTheOldCommand(t *testing.T) {
	t.Parallel()

	gate := newMachineGate(t)
	h, engine := stopHarness(t, gate)
	file := writeFlow(t, bodyFlow(stopGateBody))

	stopIn(t, engine, gate, runInBackground2(engine, file), 0)
	gate.finish(0)

	old, err := gate.Key(t.Context(), "", "", "", "", "")
	require.NoError(t, err)

	gate.command.Store("make other")

	changed, err := gate.Key(t.Context(), "", "", "", "", "")
	require.NoError(t, err)
	require.NotEqual(t, old.ID, changed.ID)

	statuses := &fakeGateStatuses{}
	h.gateStatus = statuses

	_, err = nextEngine(t, h, gate).RunFile(testItem, testProject, file, modeOff())

	require.NoError(t, err)
	assert.Equal(t, 1, gate.jobs(), "the job is on record, so the run goes on with it")
	assert.Equal(t, []string{stopGateHead + " " + model.GateKeyDigest(old.ID)}, statuses.posts, "the verdict counts for the command that ran, and not for the new one")
}

func TestGateStop_ACommandThatChangesBeforeTheJobIsOnRecordGetsAJobOfItsOwn(t *testing.T) {
	t.Parallel()

	gate := newMachineGate(t)
	gate.cut.Store(true)

	h, engine := stopHarness(t, gate)
	file := writeFlow(t, bodyFlow(stopGateBody))

	run := runInBackground2(engine, file)
	waitOn(t, condition(func() bool { return gate.jobs() == 1 }))
	require.NoError(t, engine.Shutdown(t.Context()))
	require.Error(t, receive(t, run).err)

	gate.finish(0)
	gate.command.Store("make other")

	next := runInBackground2(nextEngine(t, h, gate), file)
	gate.awaitPoll(t, next, 1)
	gate.finish(1)

	require.NoError(t, receive(t, next).err)
	assert.Equal(t, 2, gate.jobs(), "the verdict of the old command is not the verdict of the new one")
}
