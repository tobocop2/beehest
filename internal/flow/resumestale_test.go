package flow

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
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
	staleFan = "%s = gather(spawn(items = [%s], entry = \"%s\"%s), failure = \"return\")\n"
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

// refused resumes the run with no flag, waits until the store holds its refusal, and requires that each child named keeps its earlier failure.
func (r *staleRig) refused(t *testing.T, children ...string) {
	t.Helper()
	require.NoError(t, r.client.Resume(testItem))

	require.ErrorContains(t, r.ends(t, testRun), "changed since the run started")

	for _, id := range children {
		if id == testRun {
			continue
		}

		err := r.ends(t, id)
		require.Error(t, err, "the run %s", id)
		require.NotContains(t, err.Error(), "changed since the run started", "the refused run reaches no start, so it opens no child: %s", id)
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

// staleCases are the flows with more than one start of a child. refused are the children that a refused plain resume leaves as they ended.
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

// staleRunning is the refusal of a new file while the item run in the format still runs.
const staleRunning = "%s, a run below item-12-r1, still runs, and its result can come from the workflow file from before the change"

// staleRoutes are what a user does after the refusal, before the command is given again: the child ends by itself, the user cancels it, or the command runs again too early.
var staleRoutes = map[string]func(t *testing.T, rig *heldRig){
	"wait": func(*testing.T, *heldRig) {},
	"cancel": func(t *testing.T, rig *heldRig) {
		t.Helper()
		require.NoError(t, rig.client.Cancel(rig.item))
	},
	"repeat while it runs": func(t *testing.T, rig *heldRig) {
		t.Helper()
		require.ErrorContains(t, rig.client.ResumeOnThisFile(testItem), rig.refusal())
	},
}

// TestResumeStale_ARunningChildKeepsTheRunOffTheNewFile holds a child, or the child of a child, in a command of the old file while the failed run gets the new file.
// The held run then fails or is canceled, so a move that did not wait would take that end. late hides it from the first look, as a run that starts just before the pin.
func TestResumeStale_ARunningChildKeepsTheRunOffTheNewFile(t *testing.T) {
	t.Parallel()

	for item, below := range map[string]string{"21": "a child", "22": "a child of a child"} {
		for when, late := range map[string]bool{"before the pin": false, "after the pin": true} {
			for route, do := range staleRoutes {
				t.Run(below+", "+when+", "+route, func(t *testing.T) {
					t.Parallel()
					eachStore(t, func(t *testing.T, base *agentRig) {
						t.Helper()

						rig := newHeldRig(t, base, item)
						store := rig.client.flow

						if late {
							rig.client.flow = (&forkFault{list: hidesOnce(rig.run())}).over(store)
						}

						err := rig.client.ResumeOnThisFile(testItem)
						require.ErrorContains(t, err, rig.refusal())
						require.NotErrorIs(t, err, ErrWrongState, "resume --failed counts the run as refused, not as skipped")

						rig.client.flow = store

						_, pinned := pinAttributeOf(t, rig.client, testRun)
						require.Equal(t, late, pinned, "the first look comes before the pin")

						do(t, rig)

						row, err := rig.client.row(testRun)
						require.NoError(t, err)
						require.Equal(t, dbos.WorkflowStatusError, row.Status, "the run stays as it ended")

						close(rig.free)
						require.Error(t, rig.ends(t, rig.run()))
						require.NoError(t, rig.client.ResumeOnThisFile(testItem))
						require.NoError(t, rig.ends(t, testRun))
						rig.onNewFile(t, item)
					})
				})
			}
		}
	}
}

// TestResumeStale_TheRefusalNamesCommandsThatWork reads the way on of the refusal beside a running child, or the child of a child, and runs each command that it names.
// The build that started the child gives the cancel, and the build that was refused gives the resume, with the flags that the text names.
func TestResumeStale_TheRefusalNamesCommandsThatWork(t *testing.T) {
	t.Parallel()

	const (
		here  = "Run beehest cancel %s to end it"
		there = "End it with beehest cancel %s on the build that started it"
	)

	for name, c := range map[string]besideAChild{
		"child 21":                          {"21", testVersion, testVersion, "--on-this-file", here},
		"child of a child":                  {"22", testVersion, testVersion, "--on-this-file", here},
		"run and child of another build":    {"21", otherBuild, testVersion, "--on-this-build --on-this-file", there},
		"child of another build":            {"21", testVersion, otherBuild, "--on-this-file", there},
		"child of a child of another build": {"22", testVersion, otherBuild, "--on-this-file", there},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, c.follow)
		})
	}
}

// besideAChild is a move of the run of item 12 that is refused while the run of item runs below it. mover is the build of the move and child the build
// that started the run of item. The refusal ends with end, the way on for that run, and with a resume with flags.
type besideAChild struct {
	item, mover, child, flags, end string
}

func (c besideAChild) follow(t *testing.T, base *agentRig) {
	t.Helper()

	rig := newHeldRig(t, base, c.item)
	mover, canceler := rig.client, rig.client

	if c.mover == otherBuild {
		mover = rig.h.client(t, otherBuild)
	}

	store, childStore := mover.flow, canceler.flow

	if c.child == otherBuild {
		canceler = rig.h.client(t, otherBuild)
		childStore = canceler.flow
		mover.flow = (&forkFault{list: onBuild(rig.run(), canceler.version)}).over(store)
		canceler.flow = (&forkFault{list: onBuild(rig.run(), canceler.version)}).over(childStore)
	}

	move := mover.ResumeOnThisFile
	if c.mover == otherBuild {
		move = mover.ResumeOnThisBuildAndFile
	}

	err := move(testItem)
	require.EqualError(t, err, rig.refusal()+". "+fmt.Sprintf(c.end, c.item)+", or wait until it ends. Then run beehest resume 12 "+c.flags)

	require.NoError(t, canceler.Cancel(c.item))

	mover.flow, canceler.flow = store, childStore

	close(rig.free)
	require.Error(t, rig.ends(t, rig.run()))
	require.NoError(t, followMove(t, mover, err))

	if c.mover == testVersion {
		require.NoError(t, rig.ends(t, testRun))
		rig.onNewFile(t, c.item)

		return
	}

	row, err := mover.row(testRun)
	require.NoError(t, err)
	require.Equal(t, mover.version, row.ApplicationVersion, "the run moved")
	require.Equal(t, dbos.WorkflowStatusEnqueued, row.Status, "the run goes on")
}

// onBuild gives the row with the id another build, as a store that holds a run and its child of two builds.
func onBuild(id, version string) func([]dbos.WorkflowStatus, error) ([]dbos.WorkflowStatus, error) {
	return func(rows []dbos.WorkflowStatus, err error) ([]dbos.WorkflowStatus, error) {
		for i := range rows {
			if rows[i].ID == id {
				rows[i].ApplicationVersion = version
			}
		}

		return rows, err
	}
}

// namedMove is a resume of a text with the flags of its move.
var namedMove = regexp.MustCompile(`beehest resume (\S+)((?: --on-this-(?:build|file))+)`)

// followMove runs the resume that the text of err names, with the flags that it names, as beehest resume does.
func followMove(t *testing.T, client *Client, err error) error {
	t.Helper()

	named := namedMove.FindStringSubmatch(err.Error())
	require.NotNil(t, named, "the text names no resume with flags: %v", err)

	_, resumed := client.ResumeRun(named[1], strings.Contains(named[2], "--on-this-build"), strings.Contains(named[2], "--on-this-file"))

	return resumed
}

// TestResumeStale_ARepeatOfAMovePaysNothingAgain repeats the move on a run that went on over the new file and then failed at a command of its own, and on such a run that the user canceled.
func TestResumeStale_ARepeatOfAMovePaysNothingAgain(t *testing.T) {
	t.Parallel()

	for name, canceled := range map[string]bool{"a failed run": false, "a canceled run": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				flow, items, _ := staleChain(2, staleOwn)
				rig := newStaleRig(t, base, flow, map[string]int{testItem: 2, "22": 1})
				rig.write(t)
				require.NoError(t, rig.client.ResumeOnThisFile(testItem))
				require.ErrorContains(t, rig.ends(t, testRun), "fake failure")
				rig.onNewFile(t, items...)

				if canceled {
					require.NoError(t, rig.client.Cancel(testItem))
				}

				before := len(rig.h.commands.ran())

				require.NoError(t, rig.client.ResumeOnThisFile(testItem))
				require.NoError(t, rig.ends(t, testRun))
				require.Len(t, rig.h.commands.ran(), before+1, "only the failed command of the run ran again")
				require.Equal(t, 1, rig.state().total, "the finished call of the run is kept")
				rig.keepsResults(t)
			})
		})
	}
}

// TestResumeStale_AMoveThatStoppedBetweenTwoPinsGoesOn fails each write after the pin of the run, so the runs below it hold no pin when the command is given again.
func TestResumeStale_AMoveThatStoppedBetweenTwoPinsGoesOn(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		flow, items, runs := staleChain(2, staleEnds["the parent fails"])
		rig := newStaleRig(t, base, flow, map[string]int{"22": 1})
		rig.write(t)

		store := rig.client.flow
		rig.client.flow = (&forkFault{setLate: errors.New("the command stopped")}).over(store)
		require.ErrorContains(t, rig.client.ResumeOnThisFile(testItem), "the command stopped")

		rig.client.flow = store

		_, pinned := pinAttributeOf(t, rig.client, testRun)
		require.True(t, pinned, "the run holds the new file")

		_, pinned = pinAttributeOf(t, rig.client, runs[0])
		require.False(t, pinned, "its child does not")

		require.NoError(t, rig.client.ResumeOnThisFile(testItem))
		require.NoError(t, rig.ends(t, testRun))
		rig.onNewFile(t, items...)
	})
}

// TestResumeStale_AChildThatARaiseCanceledRunsAgain cancels the child 22 by the raise of gather after the child 21 failed. The refused resume drops the record of that raise together with the starts of both children.
func TestResumeStale_AChildThatARaiseCanceledRunsAgain(t *testing.T) {
	t.Parallel()

	for name, resume := range map[string]func(t *testing.T, rig *staleRig) error{
		"on the new file": func(_ *testing.T, rig *staleRig) error { return rig.client.ResumeOnThisFile(testItem) },
		"on the restored file": func(t *testing.T, rig *staleRig) error {
			t.Helper()
			require.NoError(t, os.WriteFile(rig.file, []byte(rig.flow), 0o600))

			return rig.client.Resume(testItem)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				again := newAgainRig(t, base, nil)
				again.h.commands.before = raiseCommand(again)

				rig := &staleRig{againRig: again, flow: bodyFlow("gather(spawn(items = [\"21\", \"22\"], entry = \"w\"), failure = \"raise\")\n") + staleWorker}
				rig.engine, rig.client, rig.file = again.fails(t, rig.flow, "")
				require.Equal(t, dbos.WorkflowStatusCancelled, runStatus(t, rig.engine, "item-22-r1"), "the raise canceled the open child")

				rig.write(t)
				rig.refused(t, "item-21-r1", "item-22-r1")

				steps, err := dbos.GetWorkflowSteps(rig.client.flow, testRun, dbos.WithStepsLoadOutput(true))
				require.NoError(t, err)
				require.Empty(t, raised(steps), "the refused resume dropped the record of the raise")

				require.NoError(t, resume(t, rig))

				for _, id := range []string{testRun, "item-21-r1", "item-22-r1"} {
					require.NoError(t, rig.ends(t, id), "the run %s", id)
				}
			})
		})
	}
}

// raiseCommand holds the first command of the child 22 until its run is canceled. The first command of the child 21 fails while the other one is held.
func raiseCommand(rig *againRig) func(context.Context, CommandRequest) error {
	open := make(chan struct{})

	var fails, held sync.Once

	return func(ctx context.Context, q CommandRequest) error {
		var err error

		switch {
		case q.Run[0] != "child":
		case q.Item == "21":
			fails.Do(func() {
				<-open

				err = errFake
			})
		case q.Item == "22":
			held.Do(func() {
				close(open)
				<-ctx.Done()

				err = ctx.Err()
			})
		}

		return errors.Join(err, rig.command(ctx, q))
	}
}

// TestResumeStale_OnlyAChildThatAnEngineRunsRefusesTheNewFile reads the running child as each kind of row that holds no script of the old file, and asks for a folder that no engine holds.
func TestResumeStale_OnlyAChildThatAnEngineRunsRefusesTheNewFile(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newHeldRig(t, base, "21")
		client, store, dir := rig.client, rig.client.flow, rig.client.dir

		last, err := client.newest(testItem)
		require.NoError(t, err)
		require.ErrorContains(t, client.requireNoRunningChild(testItem, last), rig.refusal())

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

		close(rig.free)
		require.ErrorContains(t, rig.ends(t, rig.run()), "fake failure")
	})
}

// heldRig is a run that failed while the item run of item stays in its first command until free is closed.
type heldRig struct {
	*staleRig

	item string
	free chan struct{}
}

// run is the id of the held run.
func (r *heldRig) run() string { return "item-" + r.item + "-r1" }

// refusal is the text that names the held run.
func (r *heldRig) refusal() string { return fmt.Sprintf(staleRunning, r.run()) }

// newHeldRig holds the child 21 beside its failed parent, or the child 22 of the failed child 21.
func newHeldRig(t *testing.T, base *agentRig, item string) *heldRig {
	t.Helper()

	body := "runs = spawn(items = [\"" + item + "\"], entry = \"w\")\ncommand(run = [\"wait\"])\n" + staleOwn + "done = gather(runs, failure = \"return\")\n" + fmt.Sprintf(staleFail, "done")
	workers := strings.Replace(staleWorker, "child", "hold", 1)
	parent := testItem

	if item == "22" {
		parent = "21"
		workers += "\ndef up(item):\n    " + indented(body)
		body = fmt.Sprintf(staleFan, "done", `"21"`, "up", "") + fmt.Sprintf(staleFail, "done")
	}

	again := newAgainRig(t, base, nil)
	again.childFails[parent] = 1

	free := make(chan struct{})
	again.h.commands.before = holdCommand(again, free)

	rig := &heldRig{staleRig: &staleRig{againRig: again, flow: bodyFlow(body) + workers}, item: item, free: free}
	rig.engine, rig.client, rig.file = again.fails(t, rig.flow, "")
	rig.write(t)

	return rig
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
			"read workflow " + testRun:                              {&forkFault{failList: 2}, func() error { return client.reopen(testRun) }},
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

// holdCommand holds the first command "hold" until free is closed, and then fails it. The command "wait" ends when that one is held.
func holdCommand(rig *againRig, free chan struct{}) func(context.Context, CommandRequest) error {
	held := make(chan struct{})

	var once sync.Once

	return func(ctx context.Context, q CommandRequest) error {
		var err error

		switch q.Run[0] {
		case "hold":
			once.Do(func() {
				close(held)
				<-free

				err = errFake
			})
		case "wait":
			<-held
		}

		return errors.Join(err, rig.command(ctx, q))
	}
}
