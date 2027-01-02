package flow

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"
)

// errHalfway is the end of a resume that a test stops between two of its writes.
var errHalfway = errors.New("the resume stopped here")

// errLateStep is the end of a command that a test fails after a gate.
var errLateStep = errors.New("the later command failed")

// halfwayStore lets the first left writes of a resume through and refuses each later one, so the store holds what a killed resume leaves.
type halfwayStore struct {
	dbos.Client

	left  int
	wrote []string
}

func (s *halfwayStore) write(id string) error {
	if s.left == 0 {
		return errHalfway
	}

	s.left--
	s.wrote = append(s.wrote, id)

	return nil
}

func (s *halfwayStore) RewindWorkflow(_ dbos.Client, id string, opts ...dbos.RewindWorkflowOption) (dbos.WorkflowHandle[any], error) {
	if err := s.write(id); err != nil {
		return nil, err
	}

	return s.Client.RewindWorkflow(s.Client, id, opts...)
}

func (s *halfwayStore) ResumeWorkflow(_ dbos.Client, id string, opts ...dbos.ResumeWorkflowOption) (dbos.WorkflowHandle[any], error) {
	if err := s.write(id); err != nil {
		return nil, err
	}

	return s.Client.ResumeWorkflow(s.Client, id, opts...)
}

func (s *halfwayStore) CancelWorkflow(_ dbos.Client, id string, opts ...dbos.CancelWorkflowOption) error {
	if err := s.write(id); err != nil {
		return err
	}

	return s.Client.CancelWorkflow(s.Client, id, opts...)
}

// stopAt gives the resume its first writes and returns the runs that it wrote.
func stopAt(t *testing.T, client *Client, writes int, resume func() error) []string {
	t.Helper()

	store := &halfwayStore{Client: client.flow, left: writes}
	client.flow = store

	defer func() { client.flow = store.Client }()

	require.ErrorIs(t, resume(), errHalfway)
	require.Zero(t, store.left, "the resume makes more than %d writes", writes)

	return store.wrote
}

// reopenAlone opens the first child of the run again and leaves the run as it ended, so the child gets an end that the run did not record.
func reopenAlone(t *testing.T, client *Client) {
	t.Helper()

	child, err := client.row(childOne)
	require.NoError(t, err)
	require.NoError(t, client.reopenClaimed(t.Context(), child))
}

// halfRig is a run whose items run the command "child". The first runs of that command fail, each with its own text, and hold keeps the command open while it is set.
type halfRig struct {
	*againRig

	engine *Engine
	client *Client
	file   string

	// fails is the number of times that the command of an item fails, and ran is the number of times that each command of an item started, by "<command> <item>".
	fails map[string]int
	ran   map[string]int
	hold  chan struct{}
}

func newHalfRig(t *testing.T, base *agentRig, fails map[string]int) *halfRig {
	t.Helper()

	r := &halfRig{againRig: newAgainRig(t, base, nil), fails: map[string]int{}, ran: map[string]int{}}
	maps.Copy(r.fails, fails)
	r.h.commands.before = r.command

	return r
}

// start runs the flow to its first failure.
func (r *halfRig) start(t *testing.T, flow string) {
	t.Helper()

	r.engine, r.client, r.file = r.againRig.fails(t, flow, "")
}

func (r *halfRig) command(ctx context.Context, q CommandRequest) error {
	key := q.Run[0] + " " + q.Item

	r.mu.Lock()
	r.ran[key]++
	nth, bad, hold := r.ran[key], r.ran[key] <= r.fails[q.Item], r.hold
	r.mu.Unlock()

	if q.Run[0] != "child" {
		return nil
	}

	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	if bad {
		return errors.New(nthFailure(q.Item, nth))
	}

	return nil
}

func nthFailure(item string, nth int) string { return fmt.Sprintf("failure %d of %s", nth, item) }

// setFails says how many runs of the command of each item fail from now on, counted from its first run.
func (r *halfRig) setFails(items []string, fails int) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, item := range items {
		r.fails[item] = fails
	}
}

// keepOpen holds each command "child" that starts from now on until release.
func (r *halfRig) keepOpen(t *testing.T) {
	t.Helper()

	r.mu.Lock()
	r.hold = make(chan struct{})
	r.mu.Unlock()
	t.Cleanup(r.release)
}

func (r *halfRig) starts(command, item string) int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.ran[command+" "+item]
}

// ends waits for the end of the run and returns its error.
func (r *halfRig) ends(t *testing.T, id string) error {
	t.Helper()

	handle, err := dbos.RetrieveWorkflow[ItemResult](r.engine.ctx, id)
	require.NoError(t, err)

	_, err = resultOfHandle(t, r.engine.ctx, handle)

	return err
}

// resumed gives one plain resume and returns the end of the run.
func (r *halfRig) resumed(t *testing.T) error {
	t.Helper()
	require.NoError(t, r.client.Resume(testItem))

	return r.ends(t, testRun)
}

const (
	halfWorker = "\ndef w(item):\n    command(run = [\"child\"])\n"
	halfBefore = "command(run = [\"before\"])\n"
	// halfFail ends the run with the error of each result that is not ok.
	halfFail  = "bad = [one.error for one in %s if not one.ok]\nif bad:\n    fail(\"; \".join(bad))\n"
	halfAfter = "command(run = [\"after\"])\n"
)

// halfShape is a flow with the items that fail in it and the writes of its resume, in their order.
// respawns holds the items that the flow starts again when the run goes back to the first item. That start refuses an item that failed, and it gives a canceled item a new attempt.
type halfShape struct {
	flow     string
	fails    []string
	writes   []string
	respawns []string
}

func halfShapes() map[string]halfShape {
	fan := func(name, items string) string { return fmt.Sprintf(staleFan, name, items, "w", "") }
	below := "\ndef up(item):\n    " + indented(halfBefore+fan("done", `"22"`)+fmt.Sprintf(halfFail, "done.results"))

	return map[string]halfShape{
		"one item": {
			flow:   bodyFlow(halfBefore+fan("done", `"21"`)+fmt.Sprintf(halfFail, "done.results")+halfAfter) + halfWorker,
			fails:  []string{"21"},
			writes: []string{testRun},
		},
		"two items of one gather": {
			flow:   bodyFlow(halfBefore+fan("done", `"21", "22"`)+fmt.Sprintf(halfFail, "done.results")+halfAfter) + halfWorker,
			fails:  []string{"21", "22"},
			writes: []string{testRun},
		},
		"a child of a child": {
			flow:   bodyFlow(halfBefore+fmt.Sprintf(staleFan, "done", `"21"`, "up", "")+fmt.Sprintf(halfFail, "done.results")+halfAfter) + halfWorker + below,
			fails:  []string{"22"},
			writes: []string{testRun},
		},
		"two gathers after each other": {
			flow:     bodyFlow(halfBefore+fan("one", `"21"`)+fan("two", `"22"`)+fmt.Sprintf(halfFail, "one.results + two.results")+halfAfter) + halfWorker,
			fails:    []string{"21", "22"},
			writes:   []string{testRun},
			respawns: []string{"22"},
		},
		"a gather that raises": {
			flow:   bodyFlow(halfBefore+"gather(spawn(items = [\"21\"], entry = \"w\"), failure = \"raise\")\n"+halfAfter) + halfWorker,
			fails:  []string{"21"},
			writes: []string{testRun},
		},
		"a first_of": {
			flow:   bodyFlow(halfBefore+"done = first_of(runs = spawn(items = [\"21\"], entry = \"w\"), name = \"first\")\n"+fmt.Sprintf(halfFail, "[done.outcome]")+halfAfter) + halfWorker,
			fails:  []string{"21"},
			writes: []string{testRun},
		},
	}
}

// halfFates are what the failed items do after the resume stopped. wrote holds the runs that the resume put back to work.
var halfFates = map[string]func(t *testing.T, rig *halfRig, shape halfShape, wrote []string){
	"succeeds": func(t *testing.T, rig *halfRig, shape halfShape, wrote []string) {
		t.Helper()

		for _, id := range wrote {
			require.NoError(t, rig.ends(t, id))
		}

		require.NoError(t, rig.resumed(t))
		rig.ranOnce(t, shape, 2)
	},
	"fails again": func(t *testing.T, rig *halfRig, shape halfShape, wrote []string) {
		t.Helper()

		for _, id := range wrote {
			require.Error(t, rig.ends(t, id))
		}

		// The second and the third resume each end with the newest failure of each item.
		for range 2 {
			err := rig.resumed(t)
			if len(shape.respawns) > 0 {
				rig.endsNew(t, err, shape)

				continue
			}

			for _, item := range shape.fails {
				require.ErrorContains(t, err, nthFailure(item, rig.starts("child", item)))
			}
		}

		rig.setFails(shape.fails, 0)
		require.NoError(t, rig.resumed(t))
		require.Equal(t, 1, rig.starts("before", testItem), "a finished step runs once")
	},
	"is canceled": func(t *testing.T, rig *halfRig, shape halfShape, wrote []string) {
		t.Helper()

		canceled := slices.DeleteFunc(slices.Clone(shape.fails), func(item string) bool { return !slices.Contains(wrote, runID(item, 1)) })
		for _, item := range canceled {
			require.NoError(t, rig.client.Cancel(item))
		}

		rig.release()

		for _, id := range wrote {
			require.Error(t, rig.ends(t, id))
		}

		// The second and the third resume leave the items that the user canceled.
		for range 2 {
			if len(canceled) == 0 {
				break
			}

			err := rig.resumed(t)
			require.ErrorContains(t, err, "ended as "+string(dbos.WorkflowStatusCancelled))

			for _, item := range shape.fails {
				require.NotContains(t, err.Error(), nthFailure(item, 1), "the run read the end of the item again")
			}
		}

		for _, item := range canceled {
			if slices.Contains(shape.respawns, item) {
				continue
			}

			require.NoError(t, rig.client.Resume(item))
			require.NoError(t, rig.ends(t, runID(item, 1)))
		}

		require.NoError(t, rig.resumed(t))
		require.Equal(t, 1, rig.starts("before", testItem), "a finished step runs once")
	},
	"still runs": func(t *testing.T, rig *halfRig, shape halfShape, _ []string) {
		t.Helper()
		require.NoError(t, rig.client.Resume(testItem))
		rig.release()
		require.NoError(t, rig.ends(t, testRun))
		rig.ranOnce(t, shape, 2)
	},
}

// endsNew requires that the run ended with the newest failure of one of its items.
func (r *halfRig) endsNew(t *testing.T, err error, shape halfShape) {
	t.Helper()
	require.Error(t, err)
	require.True(t, slices.ContainsFunc(shape.fails, func(item string) bool {
		return strings.Contains(err.Error(), nthFailure(item, r.starts("child", item)))
	}), "the error is new: %v", err)
}

// ranOnce requires that the finished steps of the run ran once and the command of each failed item as often as given.
func (r *halfRig) ranOnce(t *testing.T, shape halfShape, child int) {
	t.Helper()
	require.Equal(t, 1, r.starts("before", testItem), "a finished step runs once")
	require.Equal(t, 1, r.starts("after", testItem))

	for _, item := range shape.fails {
		require.Equal(t, child, r.starts("child", item), "the runs of the command of the item %s", item)
	}
}

// release lets the held commands of the items end.
func (r *halfRig) release() {
	r.mu.Lock()
	hold := r.hold
	r.hold = nil
	r.mu.Unlock()

	if hold != nil {
		close(hold)
	}
}

// TestResumeHalfway_AnItemThatSucceedsEndsTheRunWithSuccess has each failed item succeed after a resume that stopped.
func TestResumeHalfway_AnItemThatSucceedsEndsTheRunWithSuccess(t *testing.T) {
	t.Parallel()
	stopBeforeEachWrite(t, "succeeds")
}

// TestResumeHalfway_AnItemThatFailsAgainEndsTheRunWithItsNewError has each item fail again after a resume that stopped.
func TestResumeHalfway_AnItemThatFailsAgainEndsTheRunWithItsNewError(t *testing.T) {
	t.Parallel()
	stopBeforeEachWrite(t, "fails again")
}

// TestResumeHalfway_AnItemThatTheUserCanceledEndsTheRunWithTheCancel has the user cancel each item after a resume that stopped.
func TestResumeHalfway_AnItemThatTheUserCanceledEndsTheRunWithTheCancel(t *testing.T) {
	t.Parallel()
	stopBeforeEachWrite(t, "is canceled")
}

// TestResumeHalfway_AnItemThatStillRunsIsWaitedFor has each item still open at the next resume.
func TestResumeHalfway_AnItemThatStillRunsIsWaitedFor(t *testing.T) {
	t.Parallel()
	stopBeforeEachWrite(t, "still runs")
}

// stopBeforeEachWrite stops a resume of each shape before each of its writes. The next plain resume takes the end that each item has now.
func stopBeforeEachWrite(t *testing.T, fate string) {
	t.Helper()

	for name, shape := range halfShapes() {
		for stop := range shape.writes {
			t.Run(fmt.Sprintf("%s, stopped before write %d", name, stop+1), func(t *testing.T) {
				t.Parallel()
				eachStore(t, func(t *testing.T, base *agentRig) {
					t.Helper()

					rig := newHalfRig(t, base, nil)
					rig.setFails(shape.fails, 1)
					rig.start(t, shape.flow)

					switch fate {
					case "fails again":
						rig.setFails(shape.fails, 1000)
					case "is canceled", "still runs":
						rig.keepOpen(t)
					}

					wrote := stopAt(t, rig.client, stop, func() error { return rig.client.Resume(testItem) })
					require.Equal(t, shape.writes[:stop], append([]string{}, wrote...))
					halfFates[fate](t, rig, shape, wrote)
				})
			})
		}
	}
}

// halfLastWrite is over the number of store writes of a resume of one failed item and its run.
const halfLastWrite = 10

// TestResumeHalfwayHelper is the process that TestResumeHalfway_AKillBeforeEachStoreWriteLosesNoResult kills. No engine runs in it during the resume, so each counted write is one of the resume.
func TestResumeHalfwayHelper(t *testing.T) {
	t.Parallel()

	if *againStateDir == "" {
		t.Skip("helper of TestResumeHalfway_AKillBeforeEachStoreWriteLosesNoResult")
	}

	base, arm := helperRig(t)
	rig := newHalfRig(t, base, map[string]int{"21": 1})
	rig.start(t, halfShapes()["one item"].flow)
	require.NoError(t, rig.engine.Shutdown(t.Context()))
	arm()

	err := rig.client.Resume(testItem)
	againArmed.Store(false)
	require.NoError(t, err)
}

// TestResumeHalfway_AKillBeforeEachStoreWriteLosesNoResult kills the process of a resume before each write that it makes to the store. Then the item ends, and one plain resume ends the run.
func TestResumeHalfway_AKillBeforeEachStoreWriteLosesNoResult(t *testing.T) {
	t.Parallel()

	for at := 1; at <= halfLastWrite; at++ {
		t.Run(fmt.Sprintf("write %d", at), func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				if !killedAt(t, base, "TestResumeHalfwayHelper", "", at) {
					return
				}

				require.Less(t, at, halfLastWrite, "the test reaches the last write")
				resumeAfterHalfway(t, base)
			})
		})
	}
}

// resumeAfterHalfway starts beehest after the kill, waits for the end of the item when the dead resume put it back to work, and resumes the run when it is still failed.
func resumeAfterHalfway(t *testing.T, base *agentRig) {
	t.Helper()

	rig := newHalfRig(t, base, nil)
	rig.engine, rig.client = rig.h.engine(t), rig.h.client(t, testVersion)
	defer dumpWhenStill(t, rig.engine)()

	item, err := rig.client.row(runID("21", 1))
	require.NoError(t, err)

	run, err := rig.client.row(testRun)
	require.NoError(t, err)
	t.Logf("KILLED item=%s run=%s", item.Status, run.Status)

	if item.Status != dbos.WorkflowStatusError {
		require.NoError(t, rig.ends(t, item.ID))
	}

	if run.Status == dbos.WorkflowStatusError {
		require.NoError(t, rig.client.Resume(testItem))
	}

	require.NoError(t, rig.ends(t, testRun))
	require.Zero(t, rig.starts("before", testItem), "the step that finished before the kill does not run again")
	require.Equal(t, 1, rig.starts("child", "21"))
	require.Equal(t, 1, rig.starts("after", testItem))
}

// handledEnd is an item that ends with no success and whose end the run handles.
type handledEnd struct {
	// wait holds more arguments of the gather.
	wait string
	// child is the command of the item. cancel cancels the item.
	child func(ctx context.Context, cancel func() error, late <-chan struct{}) error
	// then is what happens to the item after the run failed at a command of its own.
	then func(t *testing.T, rig *halfRig, late chan struct{})
}

func handledEnds() map[string]handledEnd {
	nothing := func(t *testing.T, _ *halfRig, _ chan struct{}) { t.Helper() }
	fails := func(context.Context, func() error, <-chan struct{}) error { return errors.New(nthFailure("21", 1)) }

	return map[string]handledEnd{
		"the user canceled it while it ran": {"", func(ctx context.Context, cancel func() error, _ <-chan struct{}) error {
			return errors.Join(cancel(), ctx.Err())
		}, nothing},
		"the user canceled it after it failed": {"", fails, func(t *testing.T, rig *halfRig, _ chan struct{}) {
			t.Helper()
			require.NoError(t, rig.client.Cancel("21"))
		}},
		"the wait canceled it at its deadline": {`, timeout = "1s", on_timeout = "cancel"`, func(ctx context.Context, _ func() error, _ <-chan struct{}) error {
			<-ctx.Done()

			return ctx.Err()
		}, nothing},
		"it ended after the wait gave up": {`, timeout = "1s", on_timeout = "return"`, func(ctx context.Context, _ func() error, late <-chan struct{}) error {
			select {
			case <-late:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}, func(t *testing.T, rig *halfRig, late chan struct{}) {
			t.Helper()
			close(late)
			require.NoError(t, rig.ends(t, runID("21", 1)))
		}},
	}
}

// TestResumeHalfway_AHandledEndThatIsStillTheEndRunsNoStepAgain has a run that records the end of its item and goes on to a failure of its own. No resume goes back to the wait.
func TestResumeHalfway_AHandledEndThatIsStillTheEndRunsNoStepAgain(t *testing.T) {
	t.Parallel()

	for name, end := range handledEnds() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig, other, late := newHalfRig(t, base, map[string]int{testItem: 3}), base.h.client(t, testVersion), make(chan struct{})
				cancel := func() error { return other.Cancel("21") }
				rig.h.commands.before = func(ctx context.Context, q CommandRequest) error {
					if q.Item == "21" {
						return end.child(ctx, cancel, late)
					}

					return rig.command(ctx, q)
				}
				rig.start(t, bodyFlow("done = gather(spawn(items = [\"21\"], entry = \"w\")"+end.wait+", failure = \"return\")\ncommand(run = [\"saw\", str(done.results[0].ok)])\n"+staleOwn)+halfWorker)
				end.then(t, rig, late)

				for nth := 2; nth <= 3; nth++ {
					require.ErrorContains(t, rig.resumed(t), nthFailure(testItem, nth))
					require.Equal(t, 1, rig.starts("saw", testItem), "the step after the wait keeps its result")
				}
			})
		})
	}
}

// TestResumeHalfway_AnItemThatWaitsForAnotherBuildIsNotWaitedFor has a failed run beside an item that waits on the build before. A move of the run to another build does not go back to that item, which no engine of the new build runs.
func TestResumeHalfway_AnItemThatWaitsForAnotherBuildIsNotWaitedFor(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newHalfRig(t, base, map[string]int{"21": 1})
		rig.start(t, halfShapes()["one item"].flow)
		require.NoError(t, rig.engine.Shutdown(t.Context()))
		reopenAlone(t, rig.client)

		_, err := rig.h.client(t, otherBuild).ResumeRun(testItem, true, false)
		require.NoError(t, err)

		rig.h.opts.Version = otherBuild
		rig.engine = rig.h.engine(t)
		require.ErrorContains(t, rig.ends(t, testRun), nthFailure("21", 1))
	})
}

// TestResumeHalfway_AGateThatRefusedTheFolderIsReadAgain stops the resume of a run between the write of its gate and its own write.
func TestResumeHalfway_AGateThatRefusedTheFolderIsReadAgain(t *testing.T) {
	t.Parallel()

	for stop := range 2 {
		t.Run(fmt.Sprintf("stopped before write %d", stop+1), func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				h, dir, gated := base.h, base.dir, &dirtyGate{dir: base.dir}
				gated.afterFirstRead = func() { leaveStray(t, dir) }

				engine := launchHostEngine(t, h, gated)
				_, err := engine.RunFile(testItem, testProject, verdictFlow(t, ""), modeOff())
				require.ErrorContains(t, err, "To run the gate again, run beehest resume "+testItem)
				tidyStray(t, dir)

				client := h.client(t, testVersion)
				for _, id := range stopAt(t, client, stop, func() error { return client.Resume(testItem) }) {
					handle, err := dbos.RetrieveWorkflow[ExclusiveOutput](engine.ctx, id)
					require.NoError(t, err)

					_, err = handle.GetResult()
					require.NoError(t, err)
				}

				_, err = resumeAndJoin(t, engine, client)
				require.NoError(t, err)
				require.Equal(t, []string{"after True"}, h.commands.ran())
			})
		})
	}
}

// TestResumeHalfway_ALeaseThatIsQueuedAgainIsTakenAgain stops the resume after it queued the holder of the lease. The run holds no lease then, so the next resume goes back to the take.
func TestResumeHalfway_ALeaseThatIsQueuedAgainIsTakenAgain(t *testing.T) {
	t.Parallel()

	for end, stop := range map[string]func(t *testing.T, client *Client, done <-chan runOutcome){
		"a failed run": func(t *testing.T, _ *Client, done <-chan runOutcome) {
			t.Helper()
			require.Error(t, receive(t, done).err)
		},
		"a canceled run": func(t *testing.T, client *Client, _ <-chan runOutcome) {
			t.Helper()
			require.NoError(t, client.Cancel("1"))
		},
	} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				r := newLeaseRig("1")
				h := base.h
				h.commands.before = r.before
				engine := h.engine(t)
				client := h.client(t, testVersion)
				program := "boom"

				if strings.Contains(end, "canceled") {
					program = "hold"
				}

				done := r.start(t, h, engine, "1", testProject, leaseFlow("L", "30m", `command(name = "work", run = ["`+program+`", item.id])`))
				receive(t, r.entered["1"])
				stop(t, client, done)
				waitOn(t, condition(func() bool {
					state := stateOf(holderStatus(t, engine, "1"))

					return state == runCancelled || state == runFailed
				}))
				require.NoError(t, engine.Shutdown(t.Context()))

				holder := leaseHolderID(runID("1", 1), "L", 1)
				require.Equal(t, []string{holder}, stopAt(t, client, 1, func() error { return client.Resume("1") }))
				require.NoError(t, client.Resume("1"))

				steps, err := dbos.GetWorkflowSteps(client.flow, runID("1", 1))
				require.NoError(t, err)
				require.False(t, slices.ContainsFunc(steps, func(step dbos.StepInfo) bool { return step.ChildWorkflowID == holder }), "the run goes back to its take")
			})
		})
	}
}

// TestResumeHalfway_TheFailureOfALaterItemRepeatsNothingBeforeIt resumes a run whose first item succeeded and whose later item fails twice.
func TestResumeHalfway_TheFailureOfALaterItemRepeatsNothingBeforeIt(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newHalfRig(t, base, map[string]int{"22": 2})
		fan := func(name, item string) string {
			return fmt.Sprintf("%s = gather(spawn(items = [\"%s\"], entry = \"w\", name = \"%s\"), name = \"%s\", failure = \"return\")\n", name, item, name, name)
		}
		rig.start(t, bodyFlow(fan("one", "21")+againCall("a", "")+"command(run = [\"between\"])\n"+fan("two", "22")+fmt.Sprintf(halfFail, "two.results")+halfAfter)+halfWorker)

		require.Error(t, rig.resumed(t))
		require.NoError(t, rig.resumed(t))

		require.Equal(t, 1, rig.starts("between", testItem), "the finished command between the two items")
		require.Equal(t, 1, rig.state().total, "the finished agent between the two items")
		require.Equal(t, 1, rig.starts("child", "21"))
		require.Equal(t, 3, rig.starts("child", "22"))
		require.Equal(t, 1, rig.starts("after", testItem))
	})
}

// TestResumeHalfway_AGateThatPassedIsNotReadAgain resumes a run whose command after a passed gate fails twice.
func TestResumeHalfway_AGateThatPassedIsNotReadAgain(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		var between, late atomic.Int32

		h, gated := base.h, &dirtyGate{dir: base.dir}
		h.commands.before = func(_ context.Context, q CommandRequest) error {
			switch q.Run[0] {
			case "between":
				between.Add(1)
			case "late":
				if late.Add(1) <= 2 {
					return errLateStep
				}
			}

			return nil
		}

		engine := launchHostEngine(t, h, gated)
		file := writeFlow(t, bodyFlow("g = gate(name = \"check\")\ncommand(name = \"between\", run = [\"between\"])\ncommand(name = \"late\", run = [\"late\", str(g.passed)])\n"))
		_, err := engine.RunFile(testItem, testProject, file, modeOff())
		require.Error(t, err)

		client := h.client(t, testVersion)
		_, err = resumeAndJoin(t, engine, client)
		require.Error(t, err)
		_, err = resumeAndJoin(t, engine, client)
		require.NoError(t, err)

		require.EqualValues(t, 1, between.Load(), "the finished command after the gate")
		require.EqualValues(t, 1, gated.runs.Load(), "the gate")
	})
}

// TestResumeHalfway_TheComparisonTakesTheEndOfAPassedGateAsStillItsEnd asks the comparison of a resume about a passed gate. The run records the result of the gate after it, so a resume is
// past the gate and skips it before it compares (see pastJobs): a test of a whole resume cannot see a fault in the comparison.
func TestResumeHalfway_TheComparisonTakesTheEndOfAPassedGateAsStillItsEnd(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		h := base.h
		h.commands.before = func(context.Context, CommandRequest) error { return errLateStep }

		engine := launchHostEngine(t, h, &dirtyGate{dir: base.dir})
		file := writeFlow(t, bodyFlow("g = gate(name = \"check\")\ncommand(name = \"late\", run = [\"late\", str(g.passed)])\n"))
		_, err := engine.RunFile(testItem, testProject, file, modeOff())
		require.Error(t, err)

		steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun)
		require.NoError(t, err)

		at := slices.IndexFunc(steps, func(step dbos.StepInfo) bool { return step.StepName == exclusiveName })
		require.GreaterOrEqual(t, at, 0, "the run started the gate")

		client := h.client(t, testVersion)
		gate, err := client.row(steps[at].ChildWorkflowID)
		require.NoError(t, err)

		require.False(t, client.movedOn(gate, steps[at:]), "the gate passed, and the run recorded that end")
	})
}
