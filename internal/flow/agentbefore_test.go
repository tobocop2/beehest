package flow

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc"
)

func TestAgentSlots_OneAgentRunsForEachItem(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		asks  agentSlot
		taken bool
	}{
		"the same run":    {asks: agentSlot{queue: queueName, login: "one", project: "p", item: "21", run: "item-21-r1"}},
		"another run":     {asks: agentSlot{queue: queueName, login: "one", project: "p", item: "21", run: "item-21-r2"}},
		"another login":   {asks: agentSlot{queue: queueName, login: "two", project: "p", item: "21", run: "item-21-r1"}},
		"another queue":   {asks: agentSlot{queue: reviewsQueueName, login: "one", project: "p", item: "21", run: "item-21-r1"}},
		"another item":    {asks: agentSlot{queue: queueName, login: "one", project: "p", item: "22", run: "item-22-r1"}, taken: true},
		"another project": {asks: agentSlot{queue: queueName, login: "one", project: "q", item: "21", run: "item-21-r1"}, taken: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var slots agentSlots

			slots.list(&agentSlot{queue: queueName, login: "one", project: "p", item: "21", run: "item-21-r1", pid: 4242})

			taken, before := slots.take(&c.asks, 8, 8, 8)

			assert.Equal(t, c.taken, taken)
			assert.Equal(t, c.taken, before == nil)
			assert.Zero(t, slots.waitingIn(c.asks.queue), "a higher adaptive limit does not help the step")
		})
	}
}

// itemWaiter is an engine with a short stop limit that looks often, a context that bounds a wait with no end, and what the engine says on the terminal.
func itemWaiter(t *testing.T) (context.Context, *Engine, *safeBuffer) {
	t.Helper()

	shown := &safeBuffer{}
	h := newHarness(t)
	h.opts.Progress = shown
	h.jobStop = 300 * time.Millisecond

	engine := h.opened(t)
	engine.deps.Clock.Poll = pollEvery

	ctx, cancel := context.WithTimeout(t.Context(), soonBound)
	t.Cleanup(cancel)

	return ctx, engine, shown
}

// An agent that nothing told to stop is waited for no longer than the stop limit, and the terminal says what the step waits for.
func TestPhase_AStepBehindAnAgentOfItsItemWaitsForAtMostTheStopLimitAndSaysSo(t *testing.T) {
	t.Parallel()

	ctx, engine, shown := itemWaiter(t)
	engine.slots.list(&agentSlot{queue: queueName, login: "one", project: testProject, item: "21", run: "item-21-r1", pid: 4242})

	_, err := engine.takeAgentSlot(ctx, PhaseInput{Login: "two", Project: testProject, Item: "21", Run: "item-21-r2"})

	require.ErrorIs(t, err, errProgramRuns)
	require.ErrorContains(t, err, "the agent of item 21 in run item-21-r1 still runs after a wait of 300ms, so this agent step does not start beside it. Stop the process of that agent (process 4242)")
	assert.Equal(t, 1, strings.Count(shown.String(), "the agent of item 21 in run item-21-r1 still runs. The next agent step of the item, in run item-21-r2, waits for its end, for at most 300ms. Stop the process of that agent (process 4242) to go on"), shown.String())
	assert.Equal(t, 1, heldAgents(engine), "the refused step holds no slot")
}

// A process that nothing proves is not called an agent that runs: the texts say that beehest cannot tell, and ask for a look before a stop.
func TestPhase_AStepBehindALeftProcessWithNoStartTimeSaysThatBeehestCannotTell(t *testing.T) {
	t.Parallel()

	_, engine, shown := itemWaiter(t)
	slot := &agentSlot{project: testProject, item: "21", run: "item-21-r1"}
	left := &agentSlot{project: testProject, item: "21", pid: 4242, unproved: true}

	err := engine.waitBehind(slot, left, &itemWait{since: time.Now().Add(-time.Hour)})

	require.ErrorIs(t, err, errProgramRuns)
	require.ErrorContains(t, err, "process 4242 can be an agent of item 21 that an earlier start of beehest left, and beehest cannot read its start time after a wait of 300ms, so this agent step does not start beside it. Look at process 4242. If it is that agent, stop it")
	assert.Contains(t, shown.String(), "process 4242 can be an agent of item 21 that an earlier start of beehest left, and beehest cannot read its start time. The next agent step of the item, in run item-21-r1, waits for its end, for at most 300ms. Look at process 4242. If it is that agent, stop it to go on")
}

// A step that waited behind an agent of its item, and then for a place, has the whole stop limit again behind the next agent of its item.
func TestPhase_AWaitForAPlaceEndsTheWaitBehindAnAgentOfTheItem(t *testing.T) {
	t.Parallel()

	_, engine, _ := itemWaiter(t)
	slot := &agentSlot{queue: queueName, login: "one", project: testProject, item: "21", run: "item-21-r2"}
	before := &agentSlot{queue: queueName, login: "one", project: testProject, item: "21", run: "item-21-r1", pid: 4242}
	wait := itemWait{since: time.Now().Add(-time.Hour), told: true}

	require.ErrorIs(t, engine.waitBehind(slot, before, &wait), errProgramRuns, "the wait is over")
	require.NoError(t, engine.waitBehind(slot, nil, &wait))
	require.NoError(t, engine.waitBehind(slot, before, &wait), "the next wait has its own start")
	assert.False(t, wait.told, "the terminal names the next agent too")
}

// leftRow is the row that an earlier engine left for an agent of item 21 with the process pid.
func leftRow(t *testing.T, pid int) groupRow {
	t.Helper()

	started, err := proc.StartTime(t.Context(), pid)
	require.NoError(t, err)

	return groupRow{pgid: pid, started: started, item: "21", project: testProject}
}

// An agent that the start of this engine could not end holds its item, and no other one, until it ends.
func TestPhase_AnAgentThatAnEarlierEngineLeftHoldsItsItemUntilItEnds(t *testing.T) {
	t.Parallel()

	ctx, engine, shown := itemWaiter(t)
	pid := startSleeper(t)
	engine.procs.rows = []groupRow{leftRow(t, pid)}

	_, err := engine.takeAgentSlot(ctx, PhaseInput{Project: testProject, Item: "21", Run: "item-21-r1"})

	require.ErrorIs(t, err, errProgramRuns)
	require.ErrorContains(t, err, "an agent of item 21 that an earlier start of beehest left still runs after a wait of 300ms, so this agent step does not start beside it. Stop the process of that agent (process "+strconv.Itoa(pid)+")")
	assert.Contains(t, shown.String(), "waits for its end, for at most 300ms")

	for name, in := range map[string]PhaseInput{"another item": {Project: testProject, Item: "22"}, "another project": {Project: "other", Item: "21"}} {
		slot, err := engine.takeAgentSlot(ctx, in)
		require.NoError(t, err, name)
		engine.slots.leave(slot)
	}

	assert.True(t, alive(pid), "the wait stops nothing")
	require.NoError(t, proc.KillGroupID(pid))
	requireDies(t, pid)

	_, err = engine.takeAgentSlot(ctx, PhaseInput{Project: testProject, Item: "21", Run: "item-21-r1"})
	require.NoError(t, err, "the item is free when the process ended")
}

func TestGroups_LeftOfNamesOnlyAnAgentOfTheItemThatDidNotProvablyEnd(t *testing.T) {
	t.Parallel()

	pid := startSleeper(t)
	gone, goneStart, _ := startOrphan(t)
	left := leftRow(t, pid)

	reused, running, ended := left, left, left
	reused.started = "Thu Jan  1 00:00:00 1970"
	running.attempt = &attempt{}
	ended.pgid, ended.started = gone, goneStart

	for name, c := range map[string]struct {
		row   groupRow
		want  int
		state leaderState
	}{
		"it runs":                           {row: left, want: pid, state: leaderRuns},
		"another program has its number":    {row: reused},
		"it ended and its group has a rest": {row: ended},
		"it is an agent of this engine":     {row: running},
	} {
		g := newGroups(t)
		g.rows = []groupRow{c.row}

		found, state := g.leftOf(t.Context(), testProject, "21")

		assert.Equal(t, c.want, found, name)
		assert.Equal(t, c.state, state, name)
	}

	assert.True(t, alive(pid), "the look stops nothing")
}

// A start time that cannot be read proves nothing while a process has the number.
func TestGroupRow_AFailedReadOfTheStartTimeIsNoProofOfTheEnd(t *testing.T) {
	t.Parallel()

	row := groupRow{pgid: startSleeper(t), started: "then"}

	assert.Equal(t, leaderUnknown, row.leaderAt("", proc.ErrNoProcess))
	assert.Equal(t, leaderRuns, row.leaderAt("then", nil))
	assert.Equal(t, leaderGone, row.leaderAt("later", nil))

	row.pgid = 1 << 22
	assert.Equal(t, leaderGone, row.leaderAt("", proc.ErrNoProcess))
}

func TestGroups_ARowHoldsTheItemAndTheProjectOfItsAgent(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	pid := startSleeper(t)
	require.NoError(t, g.add(t.Context(), &attempt{in: ItemInput{Item: "21", Project: testProject}}, pid, "beehest-abc"))

	data, err := os.ReadFile(g.path)
	require.NoError(t, err)

	row, ok := parseRow(strings.TrimSuffix(string(data), "\n"))
	require.True(t, ok)

	want := leftRow(t, pid)
	want.unit = "beehest-abc"
	assert.Equal(t, want, row)
}

// The kill at the stop of an engine and at the next start gives no proof here, so each of them keeps the record, and the next one looks again.
func TestGroups_AKillThatCannotProveTheEndOfAnAgentKeepsItsRecord(t *testing.T) {
	g := newGroups(t)
	pid := startSleeper(t)
	owner := &attempt{in: ItemInput{Item: "21", Project: testProject}}
	require.NoError(t, g.add(t.Context(), owner, pid, ""))

	t.Setenv("PATH", psWithNoTable(t))

	_, err := g.killAll(t.Context())
	require.NoError(t, err)
	require.NoError(t, g.release(owner), "the step returns after the stop of its engine")

	data, err := os.ReadFile(g.path)
	require.NoError(t, err)
	assert.Contains(t, string(data), rowSeparator+"21"+rowSeparator+testProject, "the stop keeps the record")

	requireDies(t, pid)

	other := startSleeper(t)
	next := &groups{path: g.path}
	row := leftRow(t, other)
	require.NoError(t, (&groups{path: g.path, rows: []groupRow{row}}).write())

	done, err := next.reap(t.Context())
	require.NoError(t, err)
	require.Error(t, done.running)
	assert.Equal(t, []groupRow{row}, next.rows, "the start keeps the record")

	requireDies(t, other)

	_, state := next.leftOf(t.Context(), testProject, "21")
	assert.Equal(t, leaderGone, state, "the process ended, so the item is free")

	last := &groups{path: g.path}
	_, err = last.reap(context.Background())
	require.NoError(t, err)
	assert.Empty(t, last.rows, "the record goes when the end is proved")
}
