package flow

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
)

// numberedGate numbers the jobs of each project. A cancel of project-three reaches its job. A cancel of project-one does not, as on a host that does not answer.
type numberedGate struct {
	cleanTree

	mu      sync.Mutex
	submits map[string]int
	stopped map[string]bool
	live    map[string]bool
	started chan string
	cut     chan string
	finish  chan struct{}
}

func newNumberedGate() *numberedGate {
	return &numberedGate{
		submits: map[string]int{}, stopped: map[string]bool{}, live: map[string]bool{},
		started: make(chan string, 32), cut: make(chan string, 32), finish: make(chan struct{}),
	}
}

func (*numberedGate) Key(_ context.Context, project, item, _, _, _ string) (GateKey, error) {
	return GateKey{ID: project + "/" + item}, nil
}

func (g *numberedGate) Submit(_ context.Context, project, _, _, _, _, _ string, _ model.Slot) (GateJob, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.submits[project]++

	return GateJob{ID: fmt.Sprintf("%s-job%d", project, g.submits[project]), Head: gatedHead}, nil
}

func (g *numberedGate) Run(ctx context.Context, project, _, _ string, job GateJob) (GateResult, error) {
	if !g.start(job.ID) {
		return GateResult{}, gatepkg.ErrJobCanceled
	}

	g.started <- job.ID

	if project != "project-two" {
		select {
		case <-g.finish:
		case <-ctx.Done():
			g.end(job.ID, project == "project-three")
			g.cut <- job.ID

			return GateResult{}, ctx.Err()
		}
	}

	return GateResult{Passed: true, Head: gatedHead, Steps: commandStep(true)}, nil
}

// start says that a run waits for the job now. It reports false for a job that a cancel stopped on the host.
func (g *numberedGate) start(job string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.live[job] = !g.stopped[job]

	return g.live[job]
}

func (g *numberedGate) end(job string, stopped bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.live[job], g.stopped[job] = false, stopped
}

// isLive reports whether a run waits for the job.
func (g *numberedGate) isLive(job string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	return g.live[job]
}

// askedHosts proves the end of each job but the one of project-one, whose end it proves to a project in ends only. The first stop that project-two sends
// says so on asking and then waits for goOn, so a test decides what happens during the stop.
type askedHosts struct {
	*upHosts

	gate   *numberedGate
	first  sync.Once
	asking chan string
	goOn   chan struct{}

	askMu     sync.Mutex
	ends      map[string]bool
	calls     map[string]int
	liveStops []string
}

func (a *askedHosts) LostProof(ctx context.Context, project, _, job string) (model.LostProof, error) {
	a.note(project+" stops "+job, a.gate.isLive(job))

	if project == "project-two" {
		a.first.Do(func() {
			a.asking <- job

			select {
			case <-a.goOn:
			case <-ctx.Done():
			}
		})
	}

	if job == "project-one-job1" && !a.proves(project) {
		return noAnswer(), nil
	}

	return answered(), nil
}

func (a *askedHosts) note(call string, live bool) {
	a.askMu.Lock()
	defer a.askMu.Unlock()

	a.calls[call]++

	if live {
		a.liveStops = append(a.liveStops, call)
	}
}

func (a *askedHosts) proves(project string) bool {
	a.askMu.Lock()
	defer a.askMu.Unlock()

	return a.ends[project]
}

// prove makes the host prove the end of the job of project-one to the project.
func (a *askedHosts) prove(project string) {
	a.askMu.Lock()
	defer a.askMu.Unlock()

	a.ends[project] = true
}

func (a *askedHosts) count(call string) int {
	a.askMu.Lock()
	defer a.askMu.Unlock()

	return a.calls[call]
}

// live lists the stops that reached a job while a run waited for it.
func (a *askedHosts) live() []string {
	a.askMu.Lock()
	defer a.askMu.Unlock()

	return append([]string(nil), a.liveStops...)
}

// askedRig starts an engine on a host with three slots for gates.
func askedRig(t *testing.T, h *harness) (*numberedGate, *askedHosts, *Engine, *Client) {
	t.Helper()

	gate := newNumberedGate()
	hosts := &askedHosts{
		upHosts: &upHosts{started: true}, gate: gate, asking: make(chan string, 1), goOn: make(chan struct{}),
		ends: map[string]bool{}, calls: map[string]int{},
	}
	h.hosts = hosts
	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 3}, nil }
	engine, _ := lostEngine(t, h, gate)

	return gate, hosts, engine, h.client(t, testVersion)
}

// holdItem holds the gate of the item and waits for the end of its wait for the job.
func holdItem(t *testing.T, h *harness, gate *numberedGate, client *Client, item, job string) {
	t.Helper()

	require.NoError(t, client.HoldGate(item))
	h.tick(t)
	require.Equal(t, job, receive(t, gate.cut))
}

func TestLeftJob_AGateReleasedDuringTheStopOfItsJobIsNotStoppedAgain(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		gate, hosts, engine, client := askedRig(t, h)
		queueHostGate(engine, "project-one", "1", "A", "box")
		require.Equal(t, "project-one-job1", receive(t, gate.started))
		holdItem(t, h, gate, client, "1", "project-one-job1")

		queueHostGate(engine, "project-two", "2", "A", "box")
		require.Equal(t, "project-one-job1", receive(t, hosts.asking))
		require.NoError(t, client.ReleaseGate("1"))
		require.Equal(t, "project-one-job1", receive(t, gate.started), "the released gate waits for its job again")
		close(hosts.goOn)

		require.Equal(t, "project-two-job1", receive(t, gate.started), "a job of a live run holds no other gate back")
		close(gate.finish)
		assert.Empty(t, hosts.live(), "a job of a live run was stopped")
		assert.Equal(t, 1, hosts.count("project-two stops project-one-job1"))
	})
}

func TestLeftJob_TheNewJobOfAGateReleasedDuringAnotherStopIsNotStopped(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		gate, hosts, engine, client := askedRig(t, h)
		queueHostGate(engine, "project-one", "1", "A", "box")
		require.Equal(t, "project-one-job1", receive(t, gate.started))
		queueHostGate(engine, "project-three", "3", "A", "box")
		require.Equal(t, "project-three-job1", receive(t, gate.started))
		holdItem(t, h, gate, client, "1", "project-one-job1")
		holdItem(t, h, gate, client, "3", "project-three-job1")

		queueHostGate(engine, "project-two", "2", "A", "box")
		require.Equal(t, "project-one-job1", receive(t, hosts.asking), "the run of project-one is the first of the list")
		hosts.prove("project-three")
		require.NoError(t, client.ReleaseGate("3"))
		require.Equal(t, "project-three-job2", receive(t, gate.started), "the released gate has a new job")

		hosts.prove("project-two")
		close(hosts.goOn)
		require.Equal(t, "project-two-job1", receive(t, gate.started))
		close(gate.finish)
		assert.Empty(t, hosts.live(), "a job of a live run was stopped")
	})
}

func TestLeftJob_AGateReleasedAndHeldAgainDuringTheStopIsAskedAgain(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		gate, hosts, engine, client := askedRig(t, h)
		queueHostGate(engine, "project-one", "1", "A", "box")
		require.Equal(t, "project-one-job1", receive(t, gate.started))
		holdItem(t, h, gate, client, "1", "project-one-job1")

		queueHostGate(engine, "project-two", "2", "A", "box")
		require.Equal(t, "project-one-job1", receive(t, hosts.asking))
		require.NoError(t, client.ReleaseGate("1"))
		require.Equal(t, "project-one-job1", receive(t, gate.started))
		holdItem(t, h, gate, client, "1", "project-one-job1")
		close(hosts.goOn)

		waitOn(t, condition(func() bool { return hosts.count("project-two stops project-one-job1") > 1 }))
		hosts.prove("project-two")
		require.Equal(t, "project-two-job1", receive(t, gate.started), "the gate starts after the job of the second cancel ended")
		close(gate.finish)
	})
}

func TestLeftJob_ARunThatWasCanceledAgainIsNotTheCanceledRunOfTheList(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		_, _, engine := leaveJob(t, h, noAnswer())

		rows, err := engine.leftJobs(hostKeyPrefix + "box")
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.NoError(t, engine.stillLeft(rows[0]), "the cancel of the list is the last one")

		earlier := rows[0]
		earlier.CompletedAt = earlier.CompletedAt.Add(-time.Second)
		require.ErrorIs(t, engine.stillLeft(earlier), errLeftRunGoesOn, "the store holds a later cancel than the list")
	})
}

func TestLeftJob_AStoreThatCannotSayWhetherTheRunGoesOnRefusesTheNextJob(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	hosts, gate, engine := leaveJob(t, h, noAnswer())

	var broken sync.Once

	hosts.mu.Lock()
	hosts.afterProof = func() {
		broken.Do(func() { execOnStore(t, h, `ALTER TABLE workflow_status RENAME COLUMN queue_name TO queue_away`) })
	}
	hosts.mu.Unlock()

	err := engine.stopLeftJobs(t.Context(), "", ExclusiveInput{HostKey: hostKeyPrefix + "box"})

	execOnStore(t, h, `ALTER TABLE workflow_status RENAME COLUMN queue_away TO queue_name`)
	require.ErrorIs(t, err, errLeftRunRead)
	assert.Len(t, hosts.stopsAgain(), 1, "no stop goes out while the state of the run is not known")
	assert.Equal(t, []string{"project-one"}, gate.ran())
}
