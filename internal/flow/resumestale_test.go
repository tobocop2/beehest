package flow

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"
)

const (
	// staleNew is the place in the flow of these tests where the changed file has one more command, which shows that the item ran on the new file.
	staleNew = "    # new\n"
	// staleWorker is the function of a child: the command "child" fails as often as the test says.
	staleWorker = "\ndef w(item):\n    command(run = [\"child\"])\n" + staleNew
	// staleFan starts the children of the list in the format and reads their results.
	staleFan = "%s = gather(spawn(items = [%s], entry = \"%s\"%s))\n"
	// staleFail ends the run when one of the results in the format is not ok.
	staleFail = "if not all([one.ok for one in %s.results]):\n    fail(\"" + againFails + "\")\n"
	// staleOwn fails once in the run of the test item, after it went on past its children.
	staleOwn = "command(run = [\"child\"])\n"
)

// staleEnds are the two ways in which a run goes on after a child that failed.
var staleEnds = map[string]string{"the parent fails": fmt.Sprintf(staleFail, "done"), "the parent goes on": staleOwn}

// staleRig is the run of a workflow file whose main comes before the functions of its children, so the changed file moves no agent call of main.
type staleRig struct {
	*againRig

	engine *Engine
	client *Client
	file   string
	flow   string
}

// newStaleRig runs the flow to its first failure. fails says how often the command of each item fails.
func newStaleRig(t *testing.T, base *agentRig, flow string, fails map[string]int) *staleRig {
	t.Helper()

	rig := newAgainRig(t, base, nil)
	rig.h.listenTo(append(agentQueues(), itemsQueueOf(0), itemsQueueOf(1), itemsQueueOf(2), itemsQueueOf(3))...)
	maps.Copy(rig.childFails, fails)

	r := &staleRig{againRig: rig, flow: flow}
	r.engine, r.client, r.file = rig.fails(t, flow, "")

	return r
}

// write puts the changed file in place: each child has one more command at its end.
func (r *staleRig) write(t *testing.T) {
	t.Helper()
	require.NoError(t, os.WriteFile(r.file, []byte(strings.ReplaceAll(r.flow, staleNew, "    command(run = [\"new\"])\n")), 0o600))
}

// ends waits for the end of the run and returns its error.
func (r *staleRig) ends(t *testing.T, id string) error {
	t.Helper()

	handle, err := dbos.RetrieveWorkflow[ItemResult](r.engine.ctx, id)
	require.NoError(t, err)

	_, err = resultOfHandle(t, r.engine.ctx, handle)

	return err
}

// refused resumes the run with no flag and waits until the store holds the refusal of the run and of each child named.
func (r *staleRig) refused(t *testing.T, children ...string) {
	t.Helper()
	require.NoError(t, r.client.Resume(testItem))

	for _, id := range append([]string{testRun}, children...) {
		require.ErrorContains(t, r.ends(t, id), "changed since the run started", "the run %s", id)
	}
}

// onNewFile requires that each item named ran the command that only the changed file has, once.
func (r *staleRig) onNewFile(t *testing.T, items ...string) {
	t.Helper()

	r.h.commands.mu.Lock()
	defer r.h.commands.mu.Unlock()

	ran := map[string]int{}

	for _, q := range r.h.commands.requests {
		if q.Run[0] == "new" {
			ran[q.Item]++
		}
	}

	for _, item := range items {
		require.Equal(t, 1, ran[item], "the runs of the child %s on the new file", item)
	}
}

// staleChain is a flow whose run has one child, which has one child, down to depth. Only the deepest child runs the command that fails.
func staleChain(depth int, end string) (flow string, items, runs []string) {
	var workers strings.Builder

	for level := 1; level <= depth; level++ {
		item, below := strconv.Itoa(20+level), strconv.Itoa(21+level)
		items, runs = append(items, item), append(runs, "item-"+item+"-r1")

		body := "command(run = [\"child\"])\n"
		if level < depth {
			body = fmt.Sprintf(staleFan, "done", strconv.Quote(below), "w"+below, "") + fmt.Sprintf(staleFail, "done")
		}

		workers.WriteString("\ndef w" + item + "(item):\n    " + indented(body) + staleNew)
	}

	return bodyFlow(fmt.Sprintf(staleFan, "done", `"21"`, "w21", "")+placeCall(`"first"`, "a", "m", 1, "")+end) + workers.String(), items, runs
}

func TestResumeStale_AFailedChildRunsOnTheNewFile(t *testing.T) {
	t.Parallel()

	for depth := 1; depth <= 3; depth++ {
		for plain := range 3 {
			for name, end := range staleEnds {
				t.Run(fmt.Sprintf("depth %d, %d refused resumes, %s", depth, plain, name), func(t *testing.T) {
					t.Parallel()
					eachStore(t, func(t *testing.T, base *agentRig) {
						t.Helper()

						flow, items, runs := staleChain(depth, end)
						rig := newStaleRig(t, base, flow, map[string]int{testItem: 1, items[depth-1]: 1})
						rig.write(t)

						for range plain {
							rig.refused(t, runs...)
						}

						require.NoError(t, rig.client.ResumeOnThisFile(testItem))
						require.NoError(t, rig.ends(t, testRun))
						rig.onNewFile(t, items...)
						require.Equal(t, 1, rig.state().total, "the finished call of the run is kept")
						rig.keepsResults(t)
					})
				})
			}
		}
	}
}

// staleCases are the flows with more than one start of a child. refused are the runs that store the refusal of a plain resume.
var staleCases = map[string]struct {
	body    string
	fails   map[string]int
	refused []string
	items   []string
}{
	"two children of one spawn": {
		body:  fmt.Sprintf(staleFan, "done", `"21", "22"`, "w", "") + fmt.Sprintf(staleFail, "done"),
		fails: map[string]int{"21": 1, "22": 1}, refused: []string{"item-21-r1", "item-22-r1"}, items: []string{"21", "22"},
	},
	"two spawns after each other": {
		body: fmt.Sprintf(staleFan, "one", `"21"`, "w", "") + fmt.Sprintf(staleFan, "two", `"22"`, "w", "") +
			fmt.Sprintf(staleFail, "one") + fmt.Sprintf(staleFail, "two"),
		fails: map[string]int{"21": 1, "22": 1}, refused: []string{"item-21-r1", "item-22-r1"}, items: []string{"21", "22"},
	},
	"a child that gather started again": {
		body:  fmt.Sprintf(staleFan, "done", `"21"`, "w", ", retries = 1") + fmt.Sprintf(staleFail, "done"),
		fails: map[string]int{"21": 2}, refused: []string{"item-21-r2"}, items: []string{"21"},
	},
}

func TestResumeStale_EachChildOfTheRunRunsOnTheNewFile(t *testing.T) {
	t.Parallel()

	for name, c := range staleCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newStaleRig(t, base, bodyFlow(c.body)+staleWorker, c.fails)
				rig.write(t)
				rig.refused(t, c.refused...)

				before := len(rig.h.commands.ran())

				require.NoError(t, rig.client.ResumeOnThisFile(testItem))
				require.NoError(t, rig.ends(t, testRun))
				rig.onNewFile(t, c.items...)
				require.Len(t, rig.h.commands.ran(), before+2*len(c.items), "each child ran its failed command and the new one, once")
			})
		})
	}
}

func TestResumeStale_ARestoredFileNeedsOnePlainResume(t *testing.T) {
	t.Parallel()

	for name, end := range staleEnds {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				flow, _, runs := staleChain(2, end)
				rig := newStaleRig(t, base, flow, map[string]int{testItem: 1, "22": 1})
				rig.write(t)
				rig.refused(t, runs...)
				require.NoError(t, os.WriteFile(rig.file, []byte(flow), 0o600))

				require.NoError(t, rig.client.Resume(testItem))
				require.NoError(t, rig.ends(t, testRun))

				for _, id := range runs {
					require.NoError(t, rig.ends(t, id), "the run %s", id)
				}

				require.Equal(t, 1, rig.state().total, "the finished call of the run is kept")
			})
		})
	}
}

// TestResumeStale_AnOpenRunTakesItsChildrenToTheNewFile gives the move while no engine runs, so the plain resume left the run and its child in the queue and the move cancels both.
func TestResumeStale_AnOpenRunTakesItsChildrenToTheNewFile(t *testing.T) {
	t.Parallel()

	for name, end := range staleEnds {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				flow, items, _ := staleChain(2, end)
				rig := newStaleRig(t, base, flow, map[string]int{testItem: 1, "22": 1})
				require.NoError(t, rig.engine.Shutdown(t.Context()))
				require.NoError(t, rig.client.Resume(testItem))
				rig.write(t)
				require.NoError(t, rig.client.ResumeOnThisFile(testItem))

				rig.engine = rig.h.engine(t)
				require.NoError(t, rig.ends(t, testRun))
				rig.onNewFile(t, items...)
				require.Equal(t, 1, rig.state().total, "the finished call of the run is kept")
			})
		})
	}
}

// staleRunning is the refusal of a new file while a child still runs.
const staleRunning = "item-21-r1, a child of item-12-r1, still runs on the workflow file from before the change"

// TestResumeStale_ARunningChildKeepsTheRunOffTheNewFile holds the child in a command of the old file while the failed run gets the new file.
// The child then fails, so a move that did not wait would take that end. late hides the child from the first look, as a child that starts just before the pin.
func TestResumeStale_ARunningChildKeepsTheRunOffTheNewFile(t *testing.T) {
	t.Parallel()

	for name, late := range map[string]bool{"before the pin": false, "after the pin": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig, free := newHeldRig(t, base)
				store := rig.client.flow

				if late {
					rig.client.flow = (&forkFault{list: hidesOnce("item-21-r1")}).over(store)
				}

				err := rig.client.ResumeOnThisFile(testItem)
				require.ErrorContains(t, err, staleRunning)
				require.NotErrorIs(t, err, ErrWrongState, "resume --failed counts the run as refused, not as skipped")

				rig.client.flow = store
				row, err := rig.client.row(testRun)
				require.NoError(t, err)
				require.Equal(t, dbos.WorkflowStatusError, row.Status, "the run stays as it ended")

				_, pinned := pinAttributeOf(t, rig.client, testRun)
				require.Equal(t, late, pinned, "the first look comes before the pin")

				close(free)
				require.ErrorContains(t, rig.ends(t, "item-21-r1"), "fake failure")
				require.NoError(t, rig.client.ResumeOnThisFile(testItem))
				require.NoError(t, rig.ends(t, testRun))
				rig.onNewFile(t, "21")
			})
		})
	}
}

// TestResumeStale_OnlyAChildThatAnEngineRunsRefusesTheNewFile reads the running child as each kind of row that holds no script of the old file, and asks for a folder that no engine holds.
func TestResumeStale_OnlyAChildThatAnEngineRunsRefusesTheNewFile(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig, free := newHeldRig(t, base)
		client, store, dir := rig.client, rig.client.flow, rig.client.dir

		last, err := client.newest(testItem)
		require.NoError(t, err)
		require.ErrorContains(t, client.requireNoRunningChild(testItem, last), staleRunning)

		for name, change := range map[string]func(*dbos.WorkflowStatus){
			"a queued child": func(row *dbos.WorkflowStatus) { row.Status = dbos.WorkflowStatusEnqueued },
			"a phase":        func(row *dbos.WorkflowStatus) { row.Name = phaseName },
		} {
			client.flow = (&forkFault{list: func(rows []dbos.WorkflowStatus, err error) ([]dbos.WorkflowStatus, error) {
				for i := range rows {
					change(&rows[i])
				}

				return rows, err
			}}).over(store)
			require.NoError(t, client.requireNoRunningChild(testItem, last), name)
		}

		client.flow, client.dir = store, t.TempDir()
		require.NoError(t, client.requireNoRunningChild(testItem, last), "no engine runs the child")

		client.dir = dir

		close(free)
		require.ErrorContains(t, rig.ends(t, "item-21-r1"), "fake failure")
	})
}

// newHeldRig is a run that failed beside its child 21, which stays in its first command until free is closed and then fails once.
func newHeldRig(t *testing.T, base *agentRig) (rig *staleRig, free chan struct{}) {
	t.Helper()

	body := "runs = spawn(items = [\"21\"], entry = \"w\")\ncommand(run = [\"wait\"])\n" + staleOwn + "done = gather(runs)\n" + fmt.Sprintf(staleFail, "done")
	flow := bodyFlow(body) + strings.Replace(staleWorker, "child", "hold", 1)

	again := newAgainRig(t, base, nil)
	again.childFails[testItem] = 1

	free = make(chan struct{})
	again.h.commands.before = holdCommand(again, free)

	rig = &staleRig{againRig: again, flow: flow}
	rig.engine, rig.client, rig.file = again.fails(t, flow, "")
	rig.write(t)

	return rig, free
}

// hidesOnce takes the run out of the first list that holds it as a running child.
func hidesOnce(id string) func([]dbos.WorkflowStatus, error) ([]dbos.WorkflowStatus, error) {
	var once sync.Once

	return func(rows []dbos.WorkflowStatus, err error) ([]dbos.WorkflowStatus, error) {
		at := slices.IndexFunc(rows, func(row dbos.WorkflowStatus) bool { return row.ID == id })
		if at >= 0 {
			once.Do(func() { rows = slices.Delete(rows, at, at+1) })
		}

		return rows, err
	}
}

// TestResumeStale_AStoreThatFailsStopsTheResume fails one read or write at a time. The run stays as it ended, and the command works after it.
func TestResumeStale_AStoreThatFailsStopsTheResume(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		flow, items, runs := staleChain(1, staleEnds["the parent fails"])
		rig := newStaleRig(t, base, flow, map[string]int{items[0]: 1})
		rig.write(t)
		rig.refused(t, runs...)

		client, store, dir := rig.client, rig.client.flow, rig.client.dir
		last, err := client.newest(testItem)
		require.NoError(t, err)

		pin, err := client.pinToMove(testItem, last, true)
		require.NoError(t, err)

		for want, call := range map[string]struct {
			fault *forkFault
			do    func() error
		}{
			"read the children of " + testRun:                       {&forkFault{failList: 1}, func() error { return client.reopen(testRun) }},
			"reopen the child " + runs[0] + " of " + testRun:        {&forkFault{failList: 2}, func() error { return client.reopen(testRun) }},
			"list the children of run " + testRun:                   {&forkFault{failList: 1}, func() error { return client.pinEnded(testItem, last, pin) }},
			"pin the workflow file for run " + testRun + ": no pin": {&forkFault{set: errors.New("no pin")}, func() error { return client.pinEnded(testItem, last, pin) }},
		} {
			client.flow = call.fault.over(store)
			require.ErrorContains(t, call.do(), want)
		}

		client.flow = store
		found, err := client.lastAttempts(testRun, []dbos.StepInfo{{ChildWorkflowID: "item-77-r1"}})
		require.NoError(t, err)
		require.Equal(t, map[string]string{items[0]: runs[0], "77": "item-77-r1"}, found, "the rows of the run and a child that only a step names")

		client.dir = rig.file
		require.ErrorContains(t, client.requireNoRunningChild(testItem, last), "engine.lock")

		client.dir = dir
		require.NoError(t, client.ResumeOnThisFile(testItem))
		require.NoError(t, rig.ends(t, testRun))
		rig.onNewFile(t, items...)
	})
}

func TestKeepLast_KeepsTheLatestAttemptOfEachItem(t *testing.T) {
	t.Parallel()

	last := map[string]string{}
	for _, id := range []string{"item-21-r2", "item-21-r10", "item-21-r9", "item-a-r1-r1", "item-21-r10-4", ""} {
		keepLast(last, id)
	}

	require.Equal(t, map[string]string{"21": "item-21-r10", "a-r1": "item-a-r1-r1"}, last)
}

// holdCommand holds the command "hold" until free is closed, and fails it once. The command "wait" ends when the first one is held.
func holdCommand(rig *againRig, free chan struct{}) func(context.Context, CommandRequest) error {
	held := make(chan struct{})

	var once, fail sync.Once

	return func(ctx context.Context, q CommandRequest) error {
		switch q.Run[0] {
		case "hold":
			once.Do(func() { close(held) })
			<-free

			var err error

			fail.Do(func() { err = errFake })

			return err
		case "wait":
			<-held

			return nil
		}

		return rig.command(ctx, q)
	}
}
