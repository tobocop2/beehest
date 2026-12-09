package flow

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sizedHosts is the host keeper of a host with a size table. The host is absent until a start. A start reads the count of waiting gates, and the
// read comes between the check of the state and the change of it, so two starts that run at once both launch.
type sizedHosts struct {
	*upHosts

	smu      sync.Mutex
	absent   bool
	launches []int

	// sizedErr, deferErr and launchErr fail the call of the same name when a test sets them.
	sizedErr, deferErr, launchErr error
}

// Sized answers as the real keeper does: a size table that cannot be read gives false and the error.
func (s *sizedHosts) Sized(string, string) (bool, error) { return s.sizedErr == nil, s.sizedErr }

func (s *sizedHosts) Absent(context.Context, string, string) (bool, error) {
	s.smu.Lock()
	defer s.smu.Unlock()

	return s.absent, nil
}

func (s *sizedHosts) Defer(_ context.Context, _, cluster string) (bool, string, error) {
	s.smu.Lock()
	defer s.smu.Unlock()

	return s.absent, cmp.Or(cluster, defaultCluster), s.deferErr
}

func (s *sizedHosts) Up(_ context.Context, _, cluster string, waiting func(string) (int, error)) (bool, string, error) {
	host := cmp.Or(cluster, defaultCluster)

	s.smu.Lock()
	wasAbsent := s.absent
	s.smu.Unlock()

	if !wasAbsent {
		return false, host, nil
	}

	queued, err := waiting(host)
	if err != nil || s.launchErr != nil {
		return false, host, cmp.Or(err, s.launchErr)
	}

	<-time.After(50 * time.Millisecond)

	s.smu.Lock()
	defer s.smu.Unlock()

	s.absent = false
	s.launches = append(s.launches, queued)

	return true, host, nil
}

func (s *sizedHosts) setAbsent() {
	s.smu.Lock()
	defer s.smu.Unlock()

	s.absent = true
}

func (s *sizedHosts) launched() []int {
	s.smu.Lock()
	defer s.smu.Unlock()

	return append([]int(nil), s.launches...)
}

func sizedHarness(t *testing.T, absent bool) (*harness, *sizedHosts) {
	t.Helper()

	h, _ := placeHarness(t, []string{"A"})
	hosts := &sizedHosts{upHosts: &upHosts{}, absent: absent}
	h.hosts = hosts

	return h, hosts
}

func TestGateStart_TwelveGatesWaitOnAHostThatIsGoneAndTheNextGateStartsItWithTheCountOfTwelve(t *testing.T) {
	t.Parallel()

	h, hosts := sizedHarness(t, false)
	gated := newPlaceGate("A")
	engine := launchHostEngine(t, h, gated)

	var ended []<-chan gateEnd

	for n := 1; n <= 12; n++ {
		ended = append(ended, queueHostGate(engine, fmt.Sprintf("project-%d", n), strconv.Itoa(n), "A", "A"))

		if n == 1 {
			waitOn(t, startsReach(t, engine, gated.supersedeGate, 1))
		}
	}

	waitOn(t, condition(waitsOnHost(engine, 11)))
	assert.Empty(t, hosts.launched(), "the host was up: no gate started it")

	hosts.setAbsent()

	ended = append(ended, queueHostGate(engine, "project-13", "13", "A", "A"))

	waitOn(t, condition(func() bool { return len(hosts.launched()) == 1 }))
	assert.Equal(t, []int{12}, hosts.launched(), "the gate counts the twelve gates that wait or run on the host")

	close(gated.release)

	for _, one := range ended {
		require.NoError(t, receive(t, one).err)
	}
}

// gateSteps runs one gate on host A to its end and gives the names of the steps that its exclusive run recorded, in order.
func gateSteps(t *testing.T, h *harness) []string {
	t.Helper()

	gated := newPlaceGate("A")
	close(gated.release)

	engine := launchHostEngine(t, h, gated)
	require.NoError(t, receive(t, queueHostGate(engine, "project-one", "1", "A", "A")).err)

	rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterName(exclusiveName))
	require.NoError(t, err)
	require.Len(t, rows, 1)

	steps, err := dbos.GetWorkflowSteps(engine.ctx, rows[0].ID)
	require.NoError(t, err)

	names := make([]string, 0, len(steps))
	for _, step := range steps {
		names = append(names, step.StepName)
	}

	return names
}

func TestGateStart_AGateOnAHostWithNoSizeTableRecordsTheSameStepsAsAGateOnASizedHost(t *testing.T) {
	t.Parallel()

	unsized, _ := placeHarness(t, []string{"A"})
	plain := gateSteps(t, unsized)

	sizedRun, _ := sizedHarness(t, true)
	sized := gateSteps(t, sizedRun)

	assert.Equal(t, []string{"gate:reuse", patchMarkerPrefix + gateHostPatch, gateHostStepName, "host_job", "DBOS.getResult"}, plain, "every gate on a host records the start step behind its patch")
	assert.Equal(t, sized, plain, "a size table adds no step")
}

func TestGateStart_ARestartedGateReadsTheRecordOfItsStartAndStartsNoSecondHost(t *testing.T) {
	t.Parallel()

	h, first := sizedHarness(t, true)
	gated := newPlaceGate("A")
	deps := h.deps()
	deps.Gate = gated

	engine, err := NewEngine(t.Context(), h.opts, deps)
	require.NoError(t, err)
	dbos.RegisterWorkflow(engine.ctx, gateQueuer{engine}.queue, dbos.WithWorkflowName("test-queue-gate"))
	require.NoError(t, engine.Launch())

	ended := queueHostGate(engine, "project-one", "1", "A", "A")

	waitOn(t, startsReach(t, engine, gated.supersedeGate, 1))
	require.Equal(t, []int{0}, first.launched())
	require.NoError(t, engine.Shutdown(t.Context()))

	second := &sizedHosts{upHosts: &upHosts{}, absent: true}
	h.hosts = second
	regated := newPlaceGate("A")
	close(regated.release)

	launchHostEngine(t, h, regated)

	require.Error(t, receive(t, ended).err, "the stop of the first engine ends its wait with an error")
	require.NoError(t, receive(t, ended).err, "the second engine resumes the gate")
	assert.Empty(t, second.launched(), "the replay reads the record of the start and starts nothing")
}

func TestGateStart_TwoGatesPlacedAtOnceStartOneHost(t *testing.T) {
	t.Parallel()

	h, hosts := sizedHarness(t, true)
	gated := newPlaceGate("A")
	engine := launchHostEngine(t, h, gated)

	close(gated.release)

	first := queueHostGate(engine, "project-one", "1", "A", "A")
	second := queueHostGate(engine, "project-two", "2", "A", "A")

	require.NoError(t, receive(t, first).err)
	require.NoError(t, receive(t, second).err)
	assert.Len(t, hosts.launched(), 1, "the second gate finds the host that the first one started")
}

func TestGateStart_TheStopOfTheRunStopsAHostThatAGateStarted(t *testing.T) {
	t.Parallel()

	h, hosts := sizedHarness(t, true)
	h.flowIs(t, "def main(item):\n    up = host_up(name = \"start\", host = \"gpu-b\")\n    if up.started:\n        fail(\"host_up started the host\")\n    gate(name = \"check\")\n    host_teardown(name = \"stop\")\n")

	_, err := h.engine(t).Run(testItem, testProject)

	require.NoError(t, err)
	assert.Equal(t, []int{0}, hosts.launched(), "the first gate started the host that host_up left")
	assert.Equal(t, []string{"gpu-b"}, hosts.stopped, "the stop of the run covers the host that the gate started")
}

func TestHostUp_ALeftHostIsRecordedAsDeferredAndStartsNothing(t *testing.T) {
	t.Parallel()

	h, hosts := sizedHarness(t, true)
	s := &script{e: h.engine(t), in: ItemInput{Project: testProject}}

	got, err := s.startHost(t.Context(), "gpu-b")

	require.NoError(t, err)
	assert.Equal(t, map[string]any{"started": false, "host": "gpu-b", "deferred": true}, got.Outputs)
	assert.Empty(t, hosts.launched())
}

func TestHostUp_AHostThatCannotBeReadFailsTheCallAndAHostThatIsUpStartsNormally(t *testing.T) {
	t.Parallel()

	h, hosts := sizedHarness(t, false)
	s := &script{e: h.engine(t), in: ItemInput{Project: testProject}}

	got, err := s.startHost(t.Context(), "gpu-b")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"started": false, "host": "gpu-b"}, got.Outputs, "a host that is up is not deferred")

	hosts.deferErr = errReadHost
	_, err = s.startHost(t.Context(), "gpu-b")
	require.ErrorIs(t, err, errReadHost)
}

func TestGateStart_AGateEndsWithTheErrorOfAHostThatCannotBeStarted(t *testing.T) {
	t.Parallel()

	h, hosts := sizedHarness(t, true)
	hosts.launchErr = errReadHost

	engine := launchHostEngine(t, h, newPlaceGate("A"))

	require.Error(t, receive(t, queueHostGate(engine, "project-one", "1", "A", "A")).err)
	assert.Empty(t, hosts.launched())
}

// oldRunResumes records the gate of host A on a build with no host keeper, which has the steps of a build before every gate started its host.
// It stops that engine and resumes the gate on an engine that holds hosts, then returns the end of the gate.
func oldRunResumes(t *testing.T, hosts hostKeeper) <-chan gateEnd {
	t.Helper()

	h, _ := placeHarness(t, []string{"A"})
	h.hosts = nil
	gated := newPlaceGate("A")
	deps := h.deps()
	deps.Gate = gated

	engine, err := NewEngine(t.Context(), h.opts, deps)
	require.NoError(t, err)
	dbos.RegisterWorkflow(engine.ctx, gateQueuer{engine}.queue, dbos.WithWorkflowName("test-queue-gate"))
	require.NoError(t, engine.Launch())

	ended := queueHostGate(engine, "project-one", "1", "A", "A")

	waitOn(t, startsReach(t, engine, gated.supersedeGate, 1))
	require.NoError(t, engine.Shutdown(t.Context()))

	h.hosts = hosts
	regated := newPlaceGate("A")
	close(regated.release)

	launchHostEngine(t, h, regated)

	require.Error(t, receive(t, ended).err, "the stop of the first engine ends its wait with an error")

	return ended
}

func TestGateStart_AGateThatAnOlderBuildRecordedWithNoStartStepReplaysAndStartsNoHost(t *testing.T) {
	t.Parallel()

	hosts := newAbsentHosts(true)
	ended := oldRunResumes(t, hosts)

	require.NoError(t, receive(t, ended).err, "the record holds a job where the start step now stands, so the gate replays")
	assert.Zero(t, hosts.launched(), "a gate of an older build starts a host with no size table never")
	assert.Zero(t, hosts.asked(), "the older rule asks no host")
}

func TestGateStart_AGateThatAnOlderBuildRecordedEndsWithTheErrorOfASizeTableThatCannotBeRead(t *testing.T) {
	t.Parallel()

	hosts := &sizedHosts{upHosts: &upHosts{}, absent: true, sizedErr: errReadHost}

	require.ErrorContains(t, receive(t, oldRunResumes(t, hosts)).err, errReadHost.Error(), "the text of the read error, which crossed a recorded step and came back as a new value, not an error of the replay")
	assert.Empty(t, hosts.launched())
}
