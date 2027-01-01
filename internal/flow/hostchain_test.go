package flow

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/model"
)

// chainHosts is a host keeper with a live flag: Up starts the host when it is absent, Teardown stops it. rowAtDown reads the state of the last pass row at the moment of a stop.
type chainHosts struct {
	upHosts

	live      bool
	downs     int
	rowAtDown func() ledger.PassState
	stateAt   []ledger.PassState
	lock      sync.Mutex
}

func (c *chainHosts) Up(ctx context.Context, project, cluster string, waiting func(string) (int, error)) (bool, string, error) {
	c.lock.Lock()
	defer c.lock.Unlock()

	_, chosen, err := c.upHosts.Up(ctx, project, cluster, waiting)
	started := !c.live
	c.live = true

	return started, chosen, err
}

func (c *chainHosts) Teardown(ctx context.Context, project, cluster string) error {
	c.lock.Lock()
	defer c.lock.Unlock()

	c.downs++
	c.live = false

	if c.rowAtDown != nil {
		c.stateAt = append(c.stateAt, c.rowAtDown())
	}

	return c.upHosts.Teardown(ctx, project, cluster)
}

func (c *chainHosts) counts() (ups, downs int, live bool) {
	c.lock.Lock()
	defer c.lock.Unlock()

	return len(c.asked), c.downs, c.live
}

// hostPassFlow is a round of three passes that each ask host_up, and a finish that asks host_teardown, as the example does. end is the Starlark that the last pass runs after host_up.
func hostPassFlow(end string) string {
	return fmt.Sprintf(`def main(item):
    p = round_pass()
    if p.number == 0:
        next_pass()
        return None

    host_up(name = "round-host")
    if p.number < 3:
        next_pass()
        return None
%s

def finish(item):
    host_teardown(name = "round-teardown")
`, end)
}

// TestHostTeardown_TheNameOfTheStopOfTheEngineIsRefused gives the name through a variable, which the check of the file cannot read.
func TestHostTeardown_TheNameOfTheStopOfTheEngineIsRefused(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ label, want string }{
		"the name of the engine": {`"chain-" + "ended"`, `host_teardown: name "chain-ended" belongs to the engine`},
		"no text":                {`len("a")`, `host_teardown: for parameter "name": got int, want string`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			hosts := &chainHosts{live: true}
			h.hosts = hosts

			_, err := walkBody(t, h, "label = "+c.label+"\nhost_teardown(name = label)\n")

			require.ErrorContains(t, err, c.want)

			_, downs, _ := hosts.counts()
			require.Zero(t, downs)
		})
	}
}

// runHostChain runs the flow as a chain of the round item, waits until pass last ends in any state, and returns the host keeper.
func runHostChain(t *testing.T, flow string, live bool, last int) (*chainHosts, *Engine, *Client) {
	t.Helper()

	return runHostChainOf(t, testRound, flow, live, last)
}

// runHostChainOf is runHostChain for any item of a round: its passes and its rows in the ledger are the ones of its key.
func runHostChainOf(t *testing.T, item, flow string, live bool, last int) (*chainHosts, *Engine, *Client) {
	t.Helper()

	key, _ := model.RoundKey(item)

	h := roundOfNoRepository(t)
	hosts := &chainHosts{live: live}
	h.hosts = hosts

	engine := h.engine(t)
	client := h.client(t, testVersion)

	hosts.rowAtDown = func() ledger.PassState {
		pass, err := engine.ledger.PassOf(context.Background(), key, 1, last)
		if err != nil {
			return ledger.PassState("unread: " + err.Error())
		}

		return pass.State
	}

	_, err := engine.RunFile(item, testProject, writeFlow(t, flow), modeOff())
	require.NoError(t, err)

	waitOn(t, condition(func() bool {
		state := stateOfRun(t, client, passID(key, 1, last))

		return state != "absent" && state != runRunning && state != runQueued
	}))

	return hosts, engine, client
}

// requireChainStopped asserts the one stop of the chain: one Up, one Teardown, the host down, and the stop made while the last pass was still running.
func requireChainStopped(t *testing.T, hosts *chainHosts) {
	t.Helper()

	ups, downs, live := hosts.counts()

	assert.Equal(t, 1, ups, "ROW start: one Up for the three passes of the chain")
	assert.Equal(t, 1, downs, "ROW stop: one Teardown for the chain")
	assert.False(t, live, "ROW stop: the host is down at the end of the chain")
	assert.Equal(t, []ledger.PassState{ledger.PassState(runRunning)}, hosts.stateAt, "ROW stop: the stop ran in the finish of the last pass, while its row was still running")
}

func TestHostChain_HostUpStartsTheHostOnceForThreePasses(t *testing.T) {
	t.Parallel()

	hosts, _, client := runHostChain(t, hostPassFlow("    return None"), false, 3)

	ups, _, _ := hosts.counts()
	assert.Equal(t, 1, ups, "ROW A1: host_up starts the host once for the chain, not once for each pass")
	assert.Equal(t, runDone, stateOfRun(t, client, passID(testRoundBase, 1, 3)))
}

func TestHostChain_TheLastPassStopsTheHostOnce(t *testing.T) {
	t.Parallel()

	hosts, _, _ := runHostChain(t, hostPassFlow("    return None"), false, 3)

	requireChainStopped(t, hosts)
}

func TestHostChain_AChainThatEndsInAWaitStopsTheHost(t *testing.T) {
	t.Parallel()

	hosts, _, _ := runHostChain(t, hostPassFlow(`    return {"state": "waiting", "message": "wait for the owner"}`), false, 3)

	requireChainStopped(t, hosts)
}

func TestHostChain_AChainThatEndsAtTheBoundStopsTheHost(t *testing.T) {
	t.Parallel()

	flow := `def main(item):
    p = round_pass()
    if p.number == 0:
        next_pass()
        return None

    host_up(name = "round-host")
    if p.number > 3:
        return {"state": "waiting", "message": "the bound"}

    next_pass()
    return None

def finish(item):
    host_teardown(name = "round-teardown")
`

	hosts, _, _ := runHostChain(t, flow, false, 4)

	ups, downs, live := hosts.counts()

	assert.Equal(t, 1, ups, "ROW A4: one Up for the four passes")
	assert.Equal(t, 1, downs, "ROW A4: one Teardown, in the pass that reached the bound")
	assert.False(t, live)
	assert.Equal(t, []ledger.PassState{ledger.PassState(runRunning)}, hosts.stateAt, "ROW A4: the stop ran in the finish of the pass at the bound")
}

func TestHostChain_AChainThatEndsOnAnErrorStopsTheHost(t *testing.T) {
	t.Parallel()

	hosts, _, client := runHostChain(t, hostPassFlow(`    next_pass()
    fail("the pass failed")`), false, 3)

	assert.Equal(t, runFailed, stateOfRun(t, client, passID(testRoundBase, 1, 3)))
	assert.Equal(t, RunState("absent"), stateOfRun(t, client, passID(testRoundBase, 1, 4)), "ROW A5: the engine starts no pass after an error")

	ups, downs, live := hosts.counts()

	assert.Equal(t, 1, ups, "ROW A5: one Up for the chain")
	assert.Equal(t, 1, downs, "ROW A5: one Teardown, in the pass that failed, though it had asked for a next pass")
	assert.False(t, live)
}

func TestHostChain_AHostThatAnotherRunStartedIsNeverStopped(t *testing.T) {
	t.Parallel()

	hosts, _, client := runHostChain(t, hostPassFlow("    return None"), true, 3)

	assert.Equal(t, runDone, stateOfRun(t, client, passID(testRoundBase, 1, 3)))

	_, downs, live := hosts.counts()

	assert.Zero(t, downs, "ROW A6: no Teardown for a host that another run started")
	assert.True(t, live, "ROW A6: the host is still up")
}

func TestHostChain_AHostThatAnotherRunStartedIsAskedOnceForTheChain(t *testing.T) {
	t.Parallel()

	hosts, _, _ := runHostChain(t, hostPassFlow("    return None"), true, 3)

	ups, _, _ := hosts.counts()

	assert.Equal(t, 1, ups, "ROW A6b: host_up answers once for the chain")
}

func TestHostChain_ThePassRowsCarryTheHostThatTheChainStarted(t *testing.T) {
	t.Parallel()

	_, engine, _ := runHostChain(t, hostPassFlow("    return None"), false, 3)

	assert.Nil(t, passRow(t, engine, 1, 1).Carried.Host, "pass 1 is the first to ask, so its row holds no host")
	assert.Equal(t, &ledger.Host{Started: true, Cluster: defaultCluster}, passRow(t, engine, 1, 2).Carried.Host, "pass 1 launched the host and handed it on")
	assert.Equal(t, &ledger.Host{Started: true, Cluster: defaultCluster}, passRow(t, engine, 1, 3).Carried.Host, "pass 2 asked from the row and kept the owner")
}

func TestHostChain_ThePassRowsCarryAHostThatAnotherRunStartedAsNotOwned(t *testing.T) {
	t.Parallel()

	_, engine, _ := runHostChain(t, hostPassFlow("    return None"), true, 3)

	assert.Equal(t, &ledger.Host{Started: false, Cluster: defaultCluster}, passRow(t, engine, 1, 3).Carried.Host)
}

func TestHostChain_APassThatAsksNoHostHandsOnTheHostItInherited(t *testing.T) {
	t.Parallel()

	flow := `def main(item):
    p = round_pass()
    if p.number == 1:
        host_up(name = "first")
    if p.number < 3:
        next_pass()
    return None

def finish(item):
    host_teardown(name = "round-teardown")
`

	h := roundOfNoRepository(t)
	hosts := &chainHosts{}
	h.hosts = hosts

	engine := h.engine(t)
	client := h.client(t, testVersion)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, flow), modeOff())
	require.NoError(t, err)

	pollRunState(t, client, passID(testRoundBase, 1, 3), runDone)

	want := &ledger.Host{Started: true, Cluster: defaultCluster}
	assert.Equal(t, want, passRow(t, engine, 1, 3).Carried.Host, "pass 2 asked no host and handed on what it inherited")

	ups, downs, live := hosts.counts()
	assert.Equal(t, 1, ups)
	assert.Equal(t, 1, downs, "pass 3 asked no host and still stopped the one that the chain launched")
	assert.False(t, live)
}

func TestHostChain_AChainThatAsksNoHostWritesNoHostIntoTheRows(t *testing.T) {
	t.Parallel()

	flow := `def main(item):
    p = round_pass()
    if p.number < 2:
        next_pass()
    return None
`

	h := roundOfNoRepository(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, flow), modeOff())
	require.NoError(t, err)

	pollRunState(t, client, passID(testRoundBase, 1, 2), runDone)

	assert.Nil(t, passRow(t, engine, 1, 1).Carried.Host)
	assert.Nil(t, passRow(t, engine, 1, 2).Carried.Host)
}

func TestHostChain_AHostUpThatNamesAnotherClusterThanTheRowIsRefusedAndTheChainStopsItsOwnHost(t *testing.T) {
	t.Parallel()

	flow := `def main(item):
    p = round_pass()
    if p.number == 0:
        next_pass()
        return None

    if p.number == 1:
        host_up(name = "first")
        next_pass()
        return None

    host_up(name = "second", host = "other")
    return None

def finish(item):
    host_teardown(name = "round-teardown")
`

	hosts, _, client := runHostChain(t, flow, false, 2)

	assert.Equal(t, runFailed, stateOfRun(t, client, passID(testRoundBase, 1, 2)), "a round has one host, so the second cluster fails the pass")
	assert.Equal(t, []string{""}, hosts.asked, "the keeper is never asked for the second cluster")
	assert.Equal(t, []string{defaultCluster}, hosts.stopped, "the chain stops the cluster that it started, and no other")

	_, _, live := hosts.counts()
	assert.False(t, live)
}

func TestHostChain_AFinishThatFailsAfterAStopThatNamedAClusterStopsThatCluster(t *testing.T) {
	t.Parallel()

	flow := `def main(item):
    p = round_pass()
    if p.number == 0:
        next_pass()
        return None

    host_up(name = "round-host")
    next_pass()
    return None

def finish(item):
    p = round_pass(name = "finish-pass")
    if p.number == 1:
        host_teardown(name = "round-teardown", host = "named")
        fail("the finish failed")
`

	hosts, _, _ := runHostChain(t, flow, false, 1)

	assert.Equal(t, []string{"named"}, hosts.stopped, "the stop after the failed finish names the cluster of the refused call, not the cluster that host_up chose")
}

func TestHostChain_AFinishThatFailsAfterTheRefusedStopEndsTheChainAndStopsTheHost(t *testing.T) {
	t.Parallel()

	flow := `def main(item):
    p = round_pass()
    if p.number == 0:
        next_pass()
        return None

    host_up(name = "round-host")
    next_pass()
    return None

def finish(item):
    p = round_pass(name = "finish-pass")
    if p.number == 1:
        host_teardown(name = "round-teardown")
        fail("the finish failed")
`

	hosts, _, client := runHostChain(t, flow, false, 1)

	assert.Equal(t, runFailed, stateOfRun(t, client, passID(testRoundBase, 1, 1)))
	assert.Equal(t, RunState("absent"), stateOfRun(t, client, passID(testRoundBase, 1, 2)), "the engine starts no pass after a failed finish")

	requireChainStopped(t, hosts)
}

func TestHostChain_ALastPassThatAsksNoHostStopsTheClusterOfTheRow(t *testing.T) {
	t.Parallel()

	flow := `def main(item):
    p = round_pass()
    if p.number == 0:
        next_pass()
        return None

    if p.number == 1:
        host_up(name = "first", host = "other")
        next_pass()
    return None

def finish(item):
    host_teardown(name = "round-teardown")
`

	hosts, _, _ := runHostChain(t, flow, false, 2)

	assert.Equal(t, []string{"other"}, hosts.stopped, "pass 2 names no cluster and asked no host, so the stop takes the cluster of the row")
}

func TestHostChain_TheRunClusterWinsOverTheRowClusterInTheHandOver(t *testing.T) {
	t.Parallel()

	row := ledger.Host{Started: false, Cluster: "row"}

	assert.Equal(t, ledger.Host{Started: true, Cluster: "run"}, (&HostRun{Started: true, Cluster: "run"}).applyTo(row))
	assert.Equal(t, ledger.Host{Started: false, Cluster: "row"}, (&HostRun{Cluster: ""}).applyTo(row), "a run that used no cluster keeps the row cluster")
	assert.Equal(t, row, (*HostRun)(nil).applyTo(row))
}

func TestHostChain_TheHostOfARunNamesTheClusterThatAGateStartedBeforeTheOneThatHostUpChose(t *testing.T) {
	t.Parallel()

	gateStarted := &script{hostStarted: true, gateStarted: "gate", hostChosen: "up"}
	assert.Equal(t, &HostRun{Started: true, Cluster: "gate"}, gateStarted.hostRun(), "a gate started the host in its own cluster")

	chosen := &script{hostAsked: true, hostChosen: "up"}
	assert.Equal(t, &HostRun{Cluster: "up"}, chosen.hostRun())
}

func TestHostChain_ARunThatStartedAHostWithNoHostUpCallHandsItOn(t *testing.T) {
	t.Parallel()

	started := &script{hostStarted: true, gateStarted: "gate"}
	assert.Equal(t, &HostRun{Started: true, Cluster: "gate"}, started.hostRun(), "a gate started the host and host_up was never called")

	assert.Nil(t, (&script{}).hostRun(), "a run that asked no host and started none hands on nothing")
}

// corruptPassOneRowAtTheNextPass makes the row of pass 1 unreadable when pass 1 queues pass 2, so a later read of its own row by pass 1 fails.
func corruptPassOneRowAtTheNextPass(t *testing.T, engine *Engine) {
	t.Helper()

	_, err := engine.ledger.DB().ExecContext(t.Context(),
		`CREATE TRIGGER corrupt AFTER INSERT ON passes WHEN NEW.pass = 2 BEGIN UPDATE passes SET carried = 'x' WHERE base = NEW.base AND round = NEW.round AND pass = 1; END`)
	require.NoError(t, err)
}

func TestHostChain_APassWhoseRowCannotBeReadFailsItsHostUpAndStartsNoHost(t *testing.T) {
	t.Parallel()

	flow := `def main(item):
    p = round_pass()
    if p.number == 0:
        next_pass()
        return None

    next_pass()
    host_up(name = "round-host")
    return None
`

	h := roundOfNoRepository(t)
	hosts := &chainHosts{}
	h.hosts = hosts

	engine := h.engine(t)
	client := h.client(t, testVersion)

	corruptPassOneRowAtTheNextPass(t, engine)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, flow), modeOff())
	require.NoError(t, err)

	pollRunState(t, client, passID(testRoundBase, 1, 1), runFailed)

	ups, _, _ := hosts.counts()
	assert.Zero(t, ups, "the call failed on the row before it asked the keeper")
}

func TestHostChain_APassWhoseRowCannotBeReadFailsItsHostTeardownAndStopsNoHost(t *testing.T) {
	t.Parallel()

	flow := `def main(item):
    p = round_pass()
    if p.number == 0:
        next_pass()
        return None

    host_up(name = "round-host")
    next_pass()
    fail("the pass failed")

def finish(item):
    host_teardown(name = "round-teardown")
`

	h := roundOfNoRepository(t)
	hosts := &chainHosts{}
	h.hosts = hosts

	engine := h.engine(t)
	client := h.client(t, testVersion)

	corruptPassOneRowAtTheNextPass(t, engine)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, flow), modeOff())
	require.NoError(t, err)

	pollRunState(t, client, passID(testRoundBase, 1, 1), runFailed)

	ups, downs, _ := hosts.counts()
	assert.Equal(t, 1, ups, "pass 1 launched the host")
	assert.Zero(t, downs, "the stop failed on the row before it asked the keeper")
}

func TestHostChain_AFailedWriteOfTheHostIntoTheNextRowFailsTheEndOfThePass(t *testing.T) {
	t.Parallel()

	flow := `def main(item):
    p = round_pass()
    host_up(name = "round-host")
    next_pass()
    return None
`

	h := roundOfNoRepository(t)
	engine := h.engine(t)

	_, err := engine.ledger.DB().ExecContext(t.Context(), `CREATE TRIGGER refuse BEFORE UPDATE ON passes BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)

	_, err = engine.RunFile(testRound, testProject, writeFlow(t, flow), modeOff())
	require.ErrorContains(t, err, "end the pass of "+testRound)
}

func TestHostChain_AHandOverReadsTheRowsOfTheTwoPassesAndRefusesAMissingOne(t *testing.T) {
	t.Parallel()

	engine := roundOfNoRepository(t).engine(t)
	in := ItemInput{Item: testRound}
	ran := &HostRun{Started: true, Cluster: "box"}

	require.ErrorIs(t, engine.handOverHost(t.Context(), in, 1, 0, passID(testRoundBase, 1, 5), ran), ledger.ErrNoPass, "the row of the next pass is missing")

	require.NoError(t, engine.ledger.SetPass(t.Context(), ledger.Pass{Base: testRoundBase, Round: 1, Number: 1, Run: passID(testRoundBase, 1, 1), State: ledger.PassState(runRunning)}))
	require.NoError(t, engine.ledger.SetPass(t.Context(), ledger.Pass{Base: testRoundBase, Round: 1, Number: 2, Run: passID(testRoundBase, 1, 2), State: ledger.PassState(runRunning)}))
	require.NoError(t, engine.handOverHost(t.Context(), in, 1, 1, passID(testRoundBase, 1, 2), ran))
	assert.Equal(t, &ledger.Host{Started: true, Cluster: "box"}, passRow(t, engine, 1, 2).Carried.Host)

	_, err := engine.ledger.DB().ExecContext(t.Context(), `UPDATE passes SET carried = 'x' WHERE base = ? AND round = 1 AND pass = 1`, testRoundBase)
	require.NoError(t, err)
	require.Error(t, engine.handOverHost(t.Context(), in, 1, 1, passID(testRoundBase, 1, 2), ran), "the row of the pass that ends is unreadable")
}
