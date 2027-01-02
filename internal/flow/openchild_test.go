package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/claim"
)

// writeGate is the store of an engine. It lets the first writes of attributes and the first rewinds through, holds the next one until free is closed, and refuses it when the engine stops first.
type writeGate struct {
	dbos.Context

	mu      sync.Mutex
	left    int
	wrote   []string
	reached chan struct{}
	free    chan struct{}
}

var errGateStopped = errors.New("the engine stopped before the write")

func newWriteGate(left int) *writeGate {
	return &writeGate{left: left, reached: make(chan struct{}), free: make(chan struct{})}
}

// over puts the gate in front of the store of the engine.
func (g *writeGate) over(e *Engine) { g.Context, e.ctx = e.ctx, g }

func (g *writeGate) write(kind, id string) error {
	g.mu.Lock()
	g.wrote = append(g.wrote, kind+" "+id)
	g.left--
	hold := g.left == -1
	g.mu.Unlock()

	if !hold {
		return nil
	}

	close(g.reached)

	select {
	case <-g.free:
		return nil
	case <-g.Done():
		return errGateStopped
	}
}

func (g *writeGate) SetWorkflowAttributes(_ dbos.Client, id string, attributes map[string]any, opts ...dbos.SetWorkflowAttributesOption) error {
	kind := ""

	switch {
	case attributes[openedAttribute] != nil:
		kind = "stamp"
	case attributes[resumeAttribute] != nil:
		kind = "note"
	}

	if kind != "" {
		if err := g.write(kind, id); err != nil {
			return err
		}
	}

	return dbos.SetWorkflowAttributes(g.Context, id, attributes, opts...)
}

func (g *writeGate) RewindWorkflow(_ dbos.Client, id string, opts ...dbos.RewindWorkflowOption) (dbos.WorkflowHandle[any], error) {
	if err := g.write("rewind", id); err != nil {
		return nil, err
	}

	return dbos.RewindWorkflow[any](g.Context, id, opts...)
}

// written returns the writes that reached the gate so far.
func (g *writeGate) written() []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	return slices.Clone(g.wrote)
}

// ends waits for the end of a run and returns its error. It reads the store under the gate, because DBOS gives no typed result through another context type.
func (g *writeGate) ends(t *testing.T, id string) error {
	t.Helper()

	handle, err := dbos.RetrieveWorkflow[ItemResult](g.Context, id)
	require.NoError(t, err)

	_, err = resultOfHandle(t, g.Context, handle)

	return err
}

// rewindsOf counts the rewinds of a run in the writes of two engines.
func rewindsOf(id string, first, second []string) int {
	n := 0

	for _, write := range slices.Concat(first, second) {
		if write == "rewind "+id {
			n++
		}
	}

	return n
}

// openCrashFlow has a child that ends well, and two children that fail once, before the run fails.
func openCrashFlow() string {
	return bodyFlow("command(run = [\"before\"])\n"+fmt.Sprintf(staleFan, "good", `"23"`, "w", "")+
		fmt.Sprintf(staleFan, "done", `"21", "22"`, "w", "")+fmt.Sprintf(staleFail, "done")) + staleWorker
}

// ran counts the commands of an item that ended well.
func (r *staleRig) ran(item, command string) int {
	r.h.commands.mu.Lock()
	defer r.h.commands.mu.Unlock()

	n := 0

	for _, q := range r.h.commands.requests {
		if q.Item == item && q.Run[0] == command {
			n++
		}
	}

	return n
}

// resumes resumes the test item on its own file, or on a changed file.
func (r *staleRig) resumes(t *testing.T, changed bool) {
	t.Helper()

	if !changed {
		require.NoError(t, r.client.Resume(testItem))

		return
	}

	r.write(t)
	require.NoError(t, r.client.ResumeOnThisFile(testItem))
}

// TestOpenChild_AStopAtEachWriteOpensEachChildOnce stops the engine at each write of the start of the children, with a claim that only its holder gives back.
func TestOpenChild_AStopAtEachWriteOpensEachChildOnce(t *testing.T) {
	t.Parallel()

	writes := []string{"stamp " + childOne, "note " + childOne, "rewind " + childOne, "stamp " + childTwo, "note " + childTwo, "rewind " + childTwo}

	for left := range writes {
		for _, changed := range []bool{false, true} {
			t.Run(fmt.Sprintf("stop at %s, changed file %v", writes[left], changed), func(t *testing.T) {
				t.Parallel()
				eachStore(t, func(t *testing.T, base *agentRig) {
					t.Helper()

					rig := newStaleRig(t, base, openCrashFlow(), map[string]int{"21": 1, "22": 1})
					require.NoError(t, rig.engine.Shutdown(t.Context()))

					rig.resumes(t, changed)

					life, gate := resumerOf(t, rig.agentRig).life, newWriteGate(left)
					stopped := rig.h.engineWith(t, func(e *Engine) {
						e.deps.Lifecycle = life
						gate.over(e)
					})

					receive(t, gate.reached)

					// A stop in the middle of the step of an open child runs that step again, so the stop waits for its end.
					if left > slices.Index(writes, "rewind "+childOne) {
						waitOn(t, condition(func() bool { return rig.status(t, childOne) == dbos.WorkflowStatusSuccess }))
					}

					require.NoError(t, stopped.Shutdown(t.Context()))
					require.Equal(t, writes[:left+1], gate.wrote)

					again := newWriteGate(len(writes))
					rig.engine = rig.h.engineWith(t, func(e *Engine) {
						e.deps.Lifecycle = life
						again.over(e)
					})
					require.NoError(t, again.ends(t, testRun))
					require.Equal(t, 1, rewindsOf(childOne, writes[:left], again.written()), "the opens of 21")
					require.Equal(t, 1, rewindsOf(childTwo, writes[:left], again.written()), "the opens of 22")
					require.Equal(t, 1, rig.ran(testItem, "before"), "the finished step of the run")
					require.Equal(t, 1, rig.childStarts("23", 0), "the finished child")
					require.Equal(t, 2, rig.childStarts("21", 1), "the starts of 21")
					require.Equal(t, 2, rig.childStarts("22", 1), "the starts of 22")

					if changed {
						rig.onNewFile(t, "21", "22")
					}
				})
			})
		}
	}
}

// TestOpenChild_AKilledEngineLeavesNoClaimInTheWay kills the engine between the claim of the child and its rewind. A stop gives the claim back and a kill does not,
// so the test takes the claim again for the child, as the killed engine left it.
func TestOpenChild_AKilledEngineLeavesNoClaimInTheWay(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newStaleRig(t, base, openCrashFlow(), map[string]int{"21": 1, "22": 1})
		require.NoError(t, rig.engine.Shutdown(t.Context()))
		require.NoError(t, rig.client.Resume(testItem))

		dead, gate := resumerOf(t, rig.agentRig), newWriteGate(2)
		stopped := rig.h.engineWith(t, func(e *Engine) {
			e.deps.Lifecycle = dead.life
			gate.over(e)
		})

		receive(t, gate.reached)
		require.NoError(t, stopped.Shutdown(t.Context()))
		require.Equal(t, "rewind "+childOne, gate.wrote[2])

		child, err := dead.client.row(childOne)
		require.NoError(t, err)

		_, _, err = dead.client.takeClaim(t.Context(), "21", run{Status: child})
		require.NoError(t, err)

		rig.engine = rig.h.engineWith(t, func(e *Engine) {
			e.deps.Lifecycle = dead.life
			e.deps.Clock.Release = 5 * time.Second
		})
		require.NoError(t, rig.ends(t, testRun))
		require.Equal(t, 2, rig.childStarts("21", 1))
		require.Equal(t, 2, rig.childStarts("22", 1))
	})
}

// TestOpenChild_AStopAfterTheChildFailedAgainOpensItNoMore stops the engine after the child failed for the second time, so the replay reads a failure of this resume.
func TestOpenChild_AStopAfterTheChildFailedAgainOpensItNoMore(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newStaleRig(t, base, openCrashFlow(), map[string]int{"21": 9, "22": 1})
		require.NoError(t, rig.engine.Shutdown(t.Context()))
		require.NoError(t, rig.client.Resume(testItem))

		gate := newWriteGate(3)
		stopped := rig.h.engineWith(t, gate.over)
		receive(t, gate.reached)
		waitOn(t, condition(func() bool { return rig.status(t, childOne) == dbos.WorkflowStatusError }))
		require.NoError(t, stopped.Shutdown(t.Context()))

		rig.engine = rig.h.engine(t)
		require.ErrorContains(t, rig.ends(t, testRun), againFails)
		require.Equal(t, 2, rig.childStarts("21", 9), "one start for the run and one for the resume")
		require.Equal(t, 2, rig.childStarts("22", 1))
	})
}

// busyLife refuses each claim of the item, as a claim that another run holds, until it is freed.
type busyLife struct {
	*fakeLifecycle

	item string
	free chan struct{}
	// asked is closed at the first refusal.
	asked chan struct{}
	once  sync.Once
	// spare is the number of claims of the item that it takes before the first refusal.
	spare atomic.Int32
}

func (l *busyLife) Claim(ctx context.Context, project, item, key string) (string, error) {
	select {
	case <-l.free:
	default:
		if item == l.item && l.spare.Add(-1) < 0 {
			l.once.Do(func() { close(l.asked) })

			return "", &claim.Error{Code: claim.CodeHeld, Message: "item " + item + " is held by another run"}
		}
	}

	return l.fakeLifecycle.Claim(ctx, project, item, key)
}

// busyRig resumes a run whose child 21 failed and is held by another run, on an engine that waits for the claim up to the limit.
func busyRig(t *testing.T, base *agentRig, limit time.Duration) (*staleRig, *busyLife) {
	t.Helper()

	rig := newStaleRig(t, base, openCrashFlow(), map[string]int{"21": 1, "22": 1})
	require.NoError(t, rig.engine.Shutdown(t.Context()))
	require.NoError(t, rig.client.Resume(testItem))

	return rig, rig.busy(t, limit)
}

// busy starts an engine that finds the claim of the item 21 held, and that waits for it up to the limit.
func (r *staleRig) busy(t *testing.T, limit time.Duration) *busyLife {
	t.Helper()

	life := &busyLife{fakeLifecycle: r.h.life, item: "21", free: make(chan struct{}), asked: make(chan struct{})}
	r.engine = r.h.engineWith(t, func(e *Engine) {
		e.deps.Lifecycle = life
		e.deps.Clock.Release = limit
	})

	return life
}

func TestOpenChild_AClaimThatAnotherRunHoldsIsWaitedFor(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig, life := busyRig(t, base, eventTimeout)
		receive(t, life.asked)

		// The wait holds no lock, so a command that needs it goes on.
		require.NoError(t, rig.client.underProbe(func() error { return nil }))
		require.Equal(t, dbos.WorkflowStatusError, rig.status(t, childOne))

		close(life.free)
		require.NoError(t, rig.ends(t, testRun))
		require.Equal(t, 2, rig.childStarts("21", 1))
	})
}

// reading is a clock that goes one hour ahead at the first refusal.
func (l *busyLife) reading() time.Time {
	select {
	case <-l.asked:
		return time.Now().Add(time.Hour)
	default:
		return time.Now()
	}
}

// heldChild runs the commands of heldChildFlow. The first "go" fails when the child works, and the second one lets the work of the child fail.
type heldChild struct {
	works, goes      atomic.Int32
	started, release chan struct{}
}

func (c *heldChild) run(ctx context.Context, request CommandRequest) error {
	if request.Run[0] == "go" {
		return c.goOn()
	}

	if c.works.Add(1) == 1 {
		close(c.started)
	}

	select {
	case <-c.release:
	case <-ctx.Done():
	}

	return errFake
}

func (c *heldChild) goOn() error {
	if c.goes.Add(1) == 1 {
		<-c.started

		return errFake
	}

	close(c.release)

	return nil
}

// heldChildFlow spawns the child 21, runs the command "go", and waits for the child with call, which has a timeout.
func heldChildFlow(call string) string {
	return bodyFlow("runs = spawn(items = [\"21\"], entry = \"w\")\ncommand(run = [\"go\"])\n"+call) + "\ndef w(item):\n    command(run = [\"work\"])\n"
}

// TestOpenChild_TheWaitForAClaimEndsAtTheDeadlineOfTheCall resumes a run while its child still works. The child fails after the spawn of the resumed run, so the call that waits for it opens it again.
// Another run holds the claim of the child, and the first refusal moves the clock past the deadline of the call.
func TestOpenChild_TheWaitForAClaimEndsAtTheDeadlineOfTheCall(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ call, want string }{
		"gather":   {call: "fail(\"ended \" + gather(runs, timeout = \"10m\", on_timeout = \"return\", failure = \"return\").results[0].error)", want: "ended " + deadlineError},
		"first_of": {call: "fail(\"ended \" + first_of(runs = runs, timeout = \"10m\").kind)", want: "ended timer"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			onBothStores(t, func(t *testing.T, h *harness) {
				t.Helper()

				life := &busyLife{fakeLifecycle: h.life, item: "21", free: make(chan struct{}), asked: make(chan struct{})}
				life.spare.Store(1)

				child := &heldChild{started: make(chan struct{}), release: make(chan struct{})}
				h.commands.before = child.run

				engine := h.engineWith(t, func(e *Engine) {
					e.deps.Lifecycle = life
					e.deps.Clock.Release = 10 * time.Second
					e.deps.Clock.Reading = life.reading
				})

				_, err := engine.RunFile(testItem, testProject, writeFlow(t, heldChildFlow(test.call)), modeOff())
				require.ErrorIs(t, err, errFake)

				_, err = resumeAndJoin(t, engine, h.client(t, testVersion))
				require.ErrorContains(t, err, test.want, "the claim is still held")
				receive(t, life.asked)
				require.EqualValues(t, 1, child.works.Load(), "no start without the claim")
			})
		})
	}
}

func TestOpenChild_AClaimThatStaysHeldFailsTheRunAndTheNextResumeGoesOn(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig, life := busyRig(t, base, 50*time.Millisecond)
		receive(t, life.asked)

		handle, err := dbos.RetrieveWorkflow[ItemResult](rig.engine.ctx, testRun)
		require.NoError(t, err)

		// The window leaves room for a loaded machine, and it is far below the wait of an engine that ignores its limit.
		ended := waitOnFor(t, passWait(rig.engine.ctx, handle), 2*releaseTimeout)
		require.ErrorContains(t, ended.err, "item 21 is held by another run")
		require.Equal(t, 1, rig.childStarts("21", 1), "no start without the claim")

		close(life.free)
		require.NoError(t, rig.client.Resume(testItem))
		require.NoError(t, rig.ends(t, testRun))
		require.Equal(t, 2, rig.childStarts("21", 1))
		require.Equal(t, 1, rig.childStarts("23", 0))
	})
}

// TestOpenChild_ACancelBesideTheStartLeavesNoOpenChild gives the cancel while the run waits for the claim of the child, and while the run holds the lock before the rewind of the child.
func TestOpenChild_ACancelBesideTheStartLeavesNoOpenChild(t *testing.T) {
	t.Parallel()

	t.Run("while the run waits for the claim", func(t *testing.T) {
		t.Parallel()
		eachStore(t, func(t *testing.T, base *agentRig) {
			t.Helper()

			rig, life := busyRig(t, base, eventTimeout)
			receive(t, life.asked)
			require.NoError(t, rig.client.Cancel(testItem))
			close(life.free)
			require.Error(t, rig.ends(t, testRun))
			rig.h.tick(t)

			require.Equal(t, dbos.WorkflowStatusCancelled, rig.status(t, testRun))
			require.True(t, run{Status: dbos.WorkflowStatus{Status: rig.status(t, childOne)}}.terminal(), "the child is not open")
			require.Equal(t, 1, rig.childStarts("21", 1))
		})
	})

	t.Run("while the run holds the lock", func(t *testing.T) {
		t.Parallel()
		eachStore(t, func(t *testing.T, base *agentRig) {
			t.Helper()

			rig := newStaleRig(t, base, openCrashFlow(), map[string]int{"21": 9, "22": 9})
			require.NoError(t, rig.engine.Shutdown(t.Context()))
			require.NoError(t, rig.client.Resume(testItem))

			gate := newWriteGate(2)
			rig.engine = rig.h.engineWith(t, gate.over)
			receive(t, gate.reached)

			taken, err := lockFile(rig.client.dir, probeLockName).TryLock()
			require.NoError(t, err)
			require.False(t, taken, "the run holds the lock before the rewind of the child")

			canceled := make(chan error, 1)

			go func() { canceled <- rig.client.Cancel(testItem) }()

			close(gate.free)
			require.NoError(t, receive(t, canceled))
			require.Error(t, gate.ends(t, testRun))
			require.Error(t, gate.ends(t, childOne), "the cancel reached the child that the run opened")
			require.Equal(t, dbos.WorkflowStatusCancelled, rig.status(t, testRun))
		})
	})
}

// TestOpenChild_ARunThatIsCanceledOpensNoChild has the cancel come between the look at the child and the lock.
func TestOpenChild_ARunThatIsCanceledOpensNoChild(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newStaleRig(t, base, openCrashFlow(), map[string]int{"21": 1, "22": 1})
		require.NoError(t, rig.client.Cancel(testItem))
		require.Equal(t, dbos.WorkflowStatusCancelled, rig.status(t, testRun))

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		opener := &childOpener{client: rig.engine.asClient(), note: resumeNote{Run: testRun, Number: 1}}
		opened, err := opener.open(ctx, childOne, time.Time{})
		require.ErrorIs(t, err, context.Canceled)
		require.False(t, opened)
		require.Equal(t, dbos.WorkflowStatusError, rig.status(t, childOne))
	})
}

// TestResumeChild_AFailedChildThatNoStepReadsRunsAgain has a child that the run starts and never waits for.
func TestResumeChild_AFailedChildThatNoStepReadsRunsAgain(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		again := newAgainRig(t, base, nil)
		again.childFails[testItem], again.childFails["21"] = 1, 1

		rig := &staleRig{againRig: again, flow: bodyFlow("spawn(items = [\"21\"], entry = \"w\")\ncommand(run = [\"ended\"])\n"+staleOwn) + staleWorker}
		again.h.commands.before = func(ctx context.Context, q CommandRequest) error {
			if q.Run[0] == "ended" {
				waitOn(t, condition(func() bool { return rig.childStarts("21", 1) >= 1 }))
			}

			return again.command(ctx, q)
		}
		rig.engine, rig.client, rig.file = again.fails(t, rig.flow, "")
		require.Error(t, rig.ends(t, childOne))

		require.NoError(t, rig.client.Resume(testItem))
		require.NoError(t, rig.ends(t, testRun))
		require.NoError(t, rig.ends(t, childOne))
		require.Equal(t, 2, rig.childStarts("21", 1))
	})
}

// TestResumeChild_AChildThatTheResumedRunStartsFirstFailsOnce has a run that fails before it starts its child. The failure of the child belongs to the resume, so the run takes it.
func TestResumeChild_AChildThatTheResumedRunStartsFirstFailsOnce(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		flow := bodyFlow(staleOwn+fmt.Sprintf(staleFan, "done", `"21"`, "w", "")+fmt.Sprintf(staleFail, "done")) + staleWorker
		rig := newStaleRig(t, base, flow, map[string]int{testItem: 1, "21": 3})

		require.NoError(t, rig.client.Resume(testItem))
		require.ErrorContains(t, rig.ends(t, testRun), againFails)
		require.Equal(t, 1, rig.childStarts("21", 3))
	})
}

// TestResumeChild_AFirstOfOpensItsChildAgain has a run that takes the first end of its children with first_of and not with gather.
func TestResumeChild_AFirstOfOpensItsChildAgain(t *testing.T) {
	t.Parallel()

	one := "runs = spawn(items = [\"21\"], entry = \"w\")\nseen = first_of(runs = runs, name = \"first\")\nif not seen.outcome.ok:\n    fail(\"" + againFails + "\")\n"

	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("changed file %v", changed), func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newStaleRig(t, base, bodyFlow(one)+staleWorker, map[string]int{"21": 1})
				resume := rig.client.Resume

				if changed {
					rig.write(t)
					rig.refused(t, childOne)

					resume = rig.client.ResumeOnThisFile
				}

				require.NoError(t, resume(testItem))
				require.NoError(t, rig.ends(t, testRun))
				require.Equal(t, 2, rig.childStarts("21", 1))

				if changed {
					rig.onNewFile(t, "21")
				}
			})
		})
	}
}

// TestResumeChild_AFailureOfAChildFromBeforeTheResumeIsTakenBack has a child that still runs when the run starts it again, and fails after that.
func TestResumeChild_AFailureOfAChildFromBeforeTheResumeIsTakenBack(t *testing.T) {
	t.Parallel()

	for name, wait := range map[string]string{
		"gather":   "done = gather(runs, failure = \"return\")\n" + fmt.Sprintf(staleFail, "done"),
		"first_of": "seen = first_of(runs = runs, name = \"first\")\nif not seen.outcome.ok:\n    fail(\"" + againFails + "\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				again := newAgainRig(t, base, nil)
				again.childFails[testItem] = 1
				free := make(chan struct{})
				again.h.commands.before = holdCommand(again, free)

				body := "runs = spawn(items = [\"21\"], entry = \"w\")\ncommand(run = [\"wait\"])\n" + staleOwn + "command(run = [\"reached\"])\n" + wait
				rig := &staleRig{againRig: again, flow: bodyFlow(body) + strings.Replace(staleWorker, "child", "hold", 1)}
				rig.engine, rig.client, rig.file = again.fails(t, rig.flow, "")

				require.NoError(t, rig.client.Resume(testItem))
				waitOn(t, condition(func() bool { return rig.ran(testItem, "reached") == 1 }))
				close(free)

				require.NoError(t, rig.ends(t, testRun))
				require.Equal(t, 1, rig.ran("21", "hold"), "the child ran again once")
			})
		})
	}
}

// TestResumeChild_AChildThatTheFlowCanceledStaysCanceled has the workflow file cancel the child itself.
func TestResumeChild_AChildThatTheFlowCanceledStaysCanceled(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		again := newAgainRig(t, base, nil)
		again.childFails[testItem] = 1
		again.h.commands.before = func(ctx context.Context, q CommandRequest) error {
			if q.Run[0] == "hold" {
				<-ctx.Done()

				return ctx.Err()
			}

			return again.command(ctx, q)
		}

		body := "runs = spawn(items = [\"21\"], entry = \"w\")\ncancel(runs.runs[0], name = \"drop\")\ndone = gather(runs, failure = \"return\")\n" + staleOwn +
			"command(run = [\"saw\", str(done.results[0].ok)])\n"
		rig := &staleRig{againRig: again, flow: bodyFlow(body) + strings.Replace(staleWorker, "child", "hold", 1)}
		rig.engine, rig.client, rig.file = again.fails(t, rig.flow, "")

		require.NoError(t, rig.client.Resume(testItem))
		require.NoError(t, rig.ends(t, testRun))
		require.Equal(t, dbos.WorkflowStatusCancelled, rig.status(t, childOne))
		require.Equal(t, 1, rig.ran(testItem, "saw"))
	})
}

// TestResumeChild_ACanceledRunTakesTheEarlierFailureOfItsChild has the user cancel the run after its child failed. The resume of a canceled run writes no note, so it opens no child.
func TestResumeChild_ACanceledRunTakesTheEarlierFailureOfItsChild(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		again := newAgainRig(t, base, nil)
		again.childFails["21"] = 1
		canceled := make(chan error, 1)

		var once sync.Once

		// cancelRun cancels the run once its child failed.
		cancelRun := func() {
			client := again.h.client(t, testVersion)
			waitOn(t, condition(func() bool {
				row, err := client.row(childOne)

				return err == nil && row.Status == dbos.WorkflowStatusError
			}))

			// The engine learns of the cancel at its tick, which the harness sends.
			go func() {
				canceled <- client.Cancel(testItem)

				again.h.tick(t)
			}()
		}

		again.h.commands.before = func(ctx context.Context, q CommandRequest) error {
			if q.Run[0] == "hold" {
				once.Do(func() {
					cancelRun()
					<-ctx.Done()
				})
			}

			return errors.Join(ctx.Err(), again.command(ctx, q))
		}

		body := "runs = spawn(items = [\"21\"], entry = \"w\")\ncommand(run = [\"hold\"])\ndone = gather(runs, failure = \"return\")\n" + fmt.Sprintf(staleFail, "done")
		rig := &staleRig{againRig: again, flow: bodyFlow(body) + staleWorker}
		rig.engine, rig.client, rig.file = again.fails(t, rig.flow, "")
		require.NoError(t, receive(t, canceled))
		require.Equal(t, dbos.WorkflowStatusCancelled, rig.status(t, testRun))

		require.NoError(t, rig.client.Resume(testItem))
		require.ErrorContains(t, rig.ends(t, testRun), againFails)
		require.Equal(t, 1, rig.childStarts("21", 1))
	})
}

// TestResumeChild_ARunThatRoundPassAdoptedStaysAsItEnded has a pass that did not start the child, so its resume does not open it.
func TestResumeChild_ARunThatRoundPassAdoptedStaysAsItEnded(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)

	var starts, stops atomic.Int32

	h.commands.before = func(_ context.Context, q CommandRequest) error {
		if q.Run[0] == "w" {
			starts.Add(1)

			return errFake
		}

		pollRunState(t, client, childRun, runFailed) //nolint:contextcheck // the status reads the process file with a limit of its own

		if stops.Add(1) == 1 {
			return errFake
		}

		return nil
	}

	// The pass fails before its gather, so the gather reads the adopted run for the first time in the resumed pass.
	flow := strings.Replace(adoptFlow, `gather(p.runs, name = "fan", failure = "return")`, "command(name = \"stop\", run = [\"stop\"])\n    gather(p.runs, name = \"fan\", failure = \"raise\")", 1)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, flow), modeOff())
	require.NoError(t, err)

	pass := passID(testRoundBase, 1, 1)
	pollRunState(t, client, pass, runFailed)
	require.EqualValues(t, 1, stops.Load(), "the pass failed before its gather")

	require.NoError(t, client.underProbe(func() error { return client.reopen(pass) }))
	handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, pass)
	require.NoError(t, err)
	_, err = resultOfHandle(t, engine.ctx, handle)
	require.ErrorContains(t, err, "item 21 did not finish")
	require.EqualValues(t, 1, starts.Load())
}

// TestResumeChild_AnEditThatAddsAStartLeavesTheOthers keeps a finished child of the old file and starts the new one once.
func TestResumeChild_AnEditThatAddsAStartLeavesTheOthers(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		flow := openCrashFlow()
		rig := newStaleRig(t, base, flow, map[string]int{"21": 1, "22": 1})
		require.NoError(t, os.WriteFile(rig.file, []byte(strings.Replace(flow, staleWorker, "    "+fmt.Sprintf(staleFan, "more", `"24"`, "w", "")+staleWorker, 1)), 0o600))
		require.NoError(t, rig.client.ResumeOnThisFile(testItem))
		require.NoError(t, rig.ends(t, testRun))
		require.Equal(t, 1, rig.childStarts("23", 0))
		require.Equal(t, 1, rig.childStarts("24", 0))
	})
}

// forkAt forks the run at its first step with the prefix, waits for the end of the fork and returns its id.
func (r *staleRig) forkAt(t *testing.T, id, prefix string) string {
	t.Helper()

	steps, err := dbos.GetWorkflowSteps(r.client.flow, id)
	require.NoError(t, err)

	at := slices.IndexFunc(steps, func(step dbos.StepInfo) bool { return strings.HasPrefix(step.StepName, prefix) })
	require.GreaterOrEqual(t, at, 0)

	from, _, _ := strings.Cut(steps[at].StepName, "/")
	fork, err := r.client.Fork(ForkRequest{Run: id, Step: from})
	require.NoError(t, err)
	require.Error(t, r.ends(t, fork), "the fork reads a failure that it copied, or fails at its own command")

	return fork
}

// TestOpenChild_AnAttemptThatAnyRunOfTheForkLineReplacedStaysAsItEnded has a first attempt of the first run, and a second attempt that its fork started. The resumed run is the last fork of the line.
func TestOpenChild_AnAttemptThatAnyRunOfTheForkLineReplacedStaysAsItEnded(t *testing.T) {
	t.Parallel()

	for forks := 1; forks <= 3; forks++ {
		t.Run(fmt.Sprintf("forks %d", forks), func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				flow := bodyFlow("runs = spawn(items = [\"21\"], entry = \"w\", retries = 1)\ncommand(name = \"mid\", run = [\"child\", \"mid\"])\ndone = gather(runs, failure = \"return\")\n"+
					"command(name = \"late\", run = [\"late\"])\ncommand(name = \"end\", run = [\"child\", \"end\"])\n") + staleWorker
				rig := newStaleRig(t, base, flow, map[string]int{"21": 1, "mid": 1, "end": forks})
				require.Error(t, rig.ends(t, childOne), "the first attempt fails")

				last := rig.forkAt(t, testRun, "command:mid")
				require.NoError(t, rig.ends(t, "item-21-r2"), "the second attempt, which the first fork started")

				for range forks - 1 {
					last = rig.forkAt(t, last, "command:late")
				}

				require.NoError(t, rig.client.Resume(testItem))
				require.NoError(t, rig.ends(t, last))
				require.Equal(t, dbos.WorkflowStatusError, rig.status(t, childOne), "the replaced attempt")
				require.Equal(t, 2, rig.childStarts("21", 1), "one start for each attempt")
			})
		})
	}
}

// movedRig has a child 21 that failed and its child 22 that the user canceled, below a run that is moved to the changed file while no engine is up.
func movedRig(t *testing.T, base *agentRig) *staleRig {
	t.Helper()

	flow := bodyFlow(fmt.Sprintf(staleFan, "done", `"21"`, "up", "")+fmt.Sprintf(staleFail, "done")) + staleWorker +
		"\ndef up(item):\n    " + fmt.Sprintf(staleFan, "one", `"22"`, "w", "") + "    " + staleOwn
	rig := newStaleRig(t, base, flow, map[string]int{"21": 1, "22": 1})
	require.NoError(t, rig.client.Cancel("22"))
	require.Equal(t, dbos.WorkflowStatusCancelled, rig.status(t, childTwo))
	require.NoError(t, rig.engine.Shutdown(t.Context()))
	rig.write(t)
	require.NoError(t, rig.client.ResumeOnThisFile(testItem))

	return rig
}

// movedAll requires that the run ends well and that the move reached the canceled child of the child, once.
func (r *staleRig) movedAll(t *testing.T) {
	t.Helper()
	require.NoError(t, r.ends(t, testRun))
	require.Equal(t, dbos.WorkflowStatusSuccess, r.status(t, childOne))
	require.Equal(t, dbos.WorkflowStatusSuccess, r.status(t, childTwo), "the canceled child of the child")
	r.onNewFile(t, "22")
}

// TestOpenChild_AMoveThatStopsReachesTheCanceledChildOfTheChild stops the engine at each write of the first open.
func TestOpenChild_AMoveThatStopsReachesTheCanceledChildOfTheChild(t *testing.T) {
	t.Parallel()

	for left, write := range []string{"stamp " + childOne, "note " + childOne, "rewind " + childOne} {
		t.Run("stop at "+write, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig, gate := movedRig(t, base), newWriteGate(left)
				stopped := rig.h.engineWith(t, gate.over)
				receive(t, gate.reached)
				require.NoError(t, stopped.Shutdown(t.Context()))
				require.Equal(t, write, gate.wrote[left])

				rig.engine = rig.h.engine(t)
				rig.movedAll(t)
			})
		})
	}
}

// TestOpenChild_AMoveThatWaitsForAClaimReachesTheCanceledChildOfTheChild has the claim of the child held at the first try, and held until the run failed and the user resumed it with no flag.
func TestOpenChild_AMoveThatWaitsForAClaimReachesTheCanceledChildOfTheChild(t *testing.T) {
	t.Parallel()

	t.Run("held at the first try", func(t *testing.T) {
		t.Parallel()
		eachStore(t, func(t *testing.T, base *agentRig) {
			t.Helper()

			rig := movedRig(t, base)
			life := rig.busy(t, eventTimeout)
			receive(t, life.asked)
			close(life.free)
			rig.movedAll(t)
		})
	})

	t.Run("held until the run failed", func(t *testing.T) {
		t.Parallel()
		eachStore(t, func(t *testing.T, base *agentRig) {
			t.Helper()

			rig := movedRig(t, base)
			life := rig.busy(t, 50*time.Millisecond)
			require.ErrorContains(t, rig.ends(t, testRun), "item 21 is held by another run")
			close(life.free)
			require.NoError(t, rig.client.Resume(testItem))
			rig.movedAll(t)
		})
	})
}

// claimWaitNote is the note of a run that waits for the claim of the item 21.
const claimWaitNote = "waits for the claim of item 21"

// claimWaits counts the notes of the wait for the claim in the view of the run and in the list of the runs.
func (r *staleRig) claimWaits(t *testing.T, id string) int {
	t.Helper()

	view, err := r.client.Steps(id)
	require.NoError(t, err)

	infos, err := r.client.Status()
	require.NoError(t, err)

	notes := view.Notes()

	for _, info := range infos {
		if info.ID == id {
			notes = append(notes, info.Notes()...)
		}
	}

	return len(slices.DeleteFunc(notes, func(note string) bool { return note != claimWaitNote }))
}

// TestClaimWait_TheStatusNamesTheItemWhoseClaimTheRunWaitsFor reads both views during the wait and after it.
func TestClaimWait_TheStatusNamesTheItemWhoseClaimTheRunWaitsFor(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig, life := busyRig(t, base, eventTimeout)
		receive(t, life.asked)
		require.Equal(t, 2, rig.claimWaits(t, testRun), "one note in each view")
		require.Zero(t, rig.claimWaits(t, childOne))

		close(life.free)
		require.NoError(t, rig.ends(t, testRun))
		require.Zero(t, rig.claimWaits(t, testRun))
	})
}
