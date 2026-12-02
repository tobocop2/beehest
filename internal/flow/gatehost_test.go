package flow

import (
	"cmp"
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// eventLog lists, in order, what the host and the gate of a test did.
type eventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *eventLog) add(event string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.events = append(l.events, event)
}

func (l *eventLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]string(nil), l.events...)
}

// absentHosts is the host keeper of a host with no size table. The host is absent until a start. A start takes a moment between the check of the state
// and the change of it, so two starts that run at once both launch. Each launch is an event "up" of the log.
type absentHosts struct {
	*upHosts

	log *eventLog
	smu sync.Mutex

	// absent is the state of the host; launches counts the launches; calls counts the calls of Up.
	absent   bool
	launches int
	calls    int
	// refuses is the error of a start over a host that is neither absent nor up. unreadable is the error of a read of the state.
	refuses    error
	unreadable error
	reads      int
}

func newAbsentHosts(absent bool) *absentHosts {
	return &absentHosts{upHosts: &upHosts{}, log: &eventLog{}, absent: absent}
}

// Absent reads the state with no wait.
func (a *absentHosts) Absent(context.Context, string, string) (bool, error) {
	a.smu.Lock()
	defer a.smu.Unlock()

	a.reads++

	return a.absent && a.unreadable == nil, a.unreadable
}

func (a *absentHosts) read() int {
	a.smu.Lock()
	defer a.smu.Unlock()

	return a.reads
}

func (a *absentHosts) Up(_ context.Context, _, cluster string, _ func(string) (int, error)) (bool, string, error) {
	chosen := cmp.Or(cluster, defaultCluster)

	a.smu.Lock()
	a.calls++
	wasAbsent := a.absent
	a.smu.Unlock()

	if a.refuses != nil {
		return false, chosen, a.refuses
	}

	if !wasAbsent {
		return false, chosen, nil
	}

	<-time.After(50 * time.Millisecond)

	a.smu.Lock()
	defer a.smu.Unlock()

	a.absent = false
	a.launches++
	a.log.add("up")

	return true, chosen, nil
}

func (a *absentHosts) setAbsent() {
	a.smu.Lock()
	defer a.smu.Unlock()

	a.absent = true
}

func (a *absentHosts) launched() int {
	a.smu.Lock()
	defer a.smu.Unlock()

	return a.launches
}

func (a *absentHosts) asked() int {
	a.smu.Lock()
	defer a.smu.Unlock()

	return a.calls
}

// loggedGate logs the job of each item as "job:<item>" when it runs, and ends it green. The job of the item in loses ends with a lost host.
type loggedGate struct {
	supersedeGate

	log   *eventLog
	loses string
}

func (g loggedGate) Run(_ context.Context, _, item, _ string, _ GateJob) (GateResult, error) {
	g.log.add("job:" + item)

	if item == g.loses {
		return GateResult{}, lostError()
	}

	return GateResult{Passed: true, Head: gatedHead, Steps: commandStep(true)}, nil
}

// absentHarness is a harness whose project declares the host A, with the host keeper hosts and a gate that logs into the log of hosts.
func absentHarness(t *testing.T, hosts *absentHosts, loses string) *Engine {
	t.Helper()

	h, _ := placeHarness(t, []string{"A"})
	h.hosts = hosts
	h.facts = func(project string) model.Project {
		return model.Project{Name: project, BuildHost: "A", Host: &model.HostConfig{LostJobWait: time.Hour}}
	}

	return launchHostEngine(t, h, loggedGate{supersedeGate: newSupersedeGate(""), log: hosts.log, loses: loses})
}

func TestGateHost_AGateThatRerunsAfterAHostLossStartsTheHostAgainBeforeItsJob(t *testing.T) {
	t.Parallel()

	hosts := newAbsentHosts(false)
	hosts.prove(model.LostProof{Kind: model.LostGone})
	hosts.afterProof = hosts.setAbsent

	engine := absentHarness(t, hosts, "1")

	receive(t, queueHostGate(engine, "project-one", "1", "A", "A"))

	assert.Equal(t, []string{"job:1"}, hosts.log.all(), "the first gate lost its job on a host that was up")
	assert.Equal(t, 1, hosts.proofReads(), "the loss was proved gone")

	require.NoError(t, receive(t, queueHostGate(engine, "project-one", "2", "A", "A")).err)

	assert.Equal(t, []string{"job:1", "up", "job:2"}, hosts.log.all(), "the rerun found the host gone, started it once and then ran its job")
	assert.Equal(t, 1, hosts.launched())
}

func TestGateHost_AGateOnAHostThatIdledOutBetweenGatesStartsTheHostBeforeItsJob(t *testing.T) {
	t.Parallel()

	hosts := newAbsentHosts(false)
	engine := absentHarness(t, hosts, "")

	require.NoError(t, receive(t, queueHostGate(engine, "project-one", "1", "A", "A")).err)
	assert.Equal(t, []string{"job:1"}, hosts.log.all(), "the first gate found the host up")

	hosts.setAbsent()

	require.NoError(t, receive(t, queueHostGate(engine, "project-one", "2", "A", "A")).err)

	assert.Equal(t, []string{"job:1", "up", "job:2"}, hosts.log.all(), "the second gate found the host gone and started it before its job")
	assert.Equal(t, 1, hosts.launched())
}

func TestGateHost_AGateOnAHostThatIsUpStartsNothing(t *testing.T) {
	t.Parallel()

	hosts := newAbsentHosts(false)
	engine := absentHarness(t, hosts, "")

	require.NoError(t, receive(t, queueHostGate(engine, "project-one", "1", "A", "A")).err)

	assert.Equal(t, 1, hosts.read(), "the gate read the host once")
	assert.Zero(t, hosts.asked(), "the host was up, so no start was asked")
	assert.Zero(t, hosts.launched(), "the host was up, so nothing started")
	assert.Equal(t, []string{"job:1"}, hosts.log.all())
}

func TestGateHost_AGateOnADrainingHostSubmitsItsJobAndStartsNothing(t *testing.T) {
	t.Parallel()

	// A host that drains is not absent, so the read says false, and a start over it is refused with the state error.
	hosts := newAbsentHosts(false)
	hosts.refuses = fmt.Errorf("the host is %q: %w", model.HostDraining, model.ErrHostState)
	engine := absentHarness(t, hosts, "")

	require.NoError(t, receive(t, queueHostGate(engine, "project-one", "1", "A", "A")).err)

	assert.Zero(t, hosts.asked(), "a host that is not absent is not asked to start")
	assert.Zero(t, hosts.launched(), "a draining host is not started")
	assert.Equal(t, []string{"job:1"}, hosts.log.all(), "the gate submitted its job")
}

func TestGateHost_AGateThatFindsTheHostDrainingUnderTheLockSubmitsItsJob(t *testing.T) {
	t.Parallel()

	hosts := newAbsentHosts(true)
	hosts.refuses = fmt.Errorf("the host is %q: %w", model.HostDraining, model.ErrHostState)
	engine := absentHarness(t, hosts, "")

	require.NoError(t, receive(t, queueHostGate(engine, "project-one", "1", "A", "A")).err)

	assert.Equal(t, 1, hosts.asked(), "the gate asked the host")
	assert.Zero(t, hosts.launched(), "a draining host is not started")
	assert.Equal(t, []string{"job:1"}, hosts.log.all(), "the gate submitted its job")
}

func TestGateHost_TwoGatesOnAnAbsentHostStartItOnce(t *testing.T) {
	t.Parallel()

	hosts := newAbsentHosts(true)
	engine := absentHarness(t, hosts, "")

	first := queueHostGate(engine, "project-one", "1", "A", "A")
	second := queueHostGate(engine, "project-two", "2", "A", "A")

	require.NoError(t, receive(t, first).err)
	require.NoError(t, receive(t, second).err)

	assert.Equal(t, 1, hosts.launched(), "the second gate finds the host that the first one started, under the placement lock")
	assert.Equal(t, "up", hosts.log.all()[0], "the host starts before any job")
}

func TestGateHost_AGateOnAHostThatIsUpTakesNoPlacementLockAndWaitsForNone(t *testing.T) {
	t.Parallel()

	hosts := newAbsentHosts(false)
	engine := absentHarness(t, hosts, "")

	engine.placement.Lock()
	defer engine.placement.Unlock()

	require.NoError(t, receive(t, queueHostGate(engine, "project-one", "1", "A", "A")).err, "the gate ended while another start held the placement lock")
	assert.Equal(t, 1, hosts.read(), "the gate read the host once")
}

func TestGateHost_AGateOnAnAbsentHostWaitsForThePlacementLockBeforeItStartsTheHost(t *testing.T) {
	t.Parallel()

	hosts := newAbsentHosts(true)
	engine := absentHarness(t, hosts, "")

	engine.placement.Lock()

	ended := queueHostGate(engine, "project-one", "1", "A", "A")

	<-time.After(300 * time.Millisecond)
	assert.Zero(t, hosts.asked(), "the gate asked for no start while another start held the lock")

	engine.placement.Unlock()

	require.NoError(t, receive(t, ended).err)
	assert.Equal(t, 1, hosts.launched())
}

func TestGateHost_AGateOnAHostThatCannotBeReadEndsWithTheErrorOfTheDiskRead(t *testing.T) {
	t.Parallel()

	hosts := newAbsentHosts(false)
	hosts.unreadable = fmt.Errorf("the host does not answer: %w", host.ErrDiskRead)
	engine := absentHarness(t, hosts, "")

	got := receive(t, queueHostGate(engine, "project-one", "1", "A", "A"))

	require.ErrorIs(t, got.err, host.ErrDiskRead, "a read that fails ends as the refusal of the submit did")
	assert.Zero(t, hosts.asked())
	assert.Empty(t, hosts.log.all(), "the job did not run")
}
