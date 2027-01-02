package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"
)

// eachForkCount runs the test on each store for a run that no fork made, for a fork of it and for a fork of that fork.
func eachForkCount(t *testing.T, test func(t *testing.T, base *agentRig, forks int)) {
	t.Helper()

	for forks := range 3 {
		t.Run(fmt.Sprintf("forks %d", forks), func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()
				test(t, base, forks)
			})
		})
	}
}

// failsInParent sets how often the command "child" of the run of the test item fails from now on.
func (r *staleRig) failsInParent(n int) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.childFails[testItem] = n
}

// forkedHeld is a failed run of item 12, or the last of the forks of it, beside the child 21 that the first run started and that still runs.
// It returns the rig and the id of that last run.
func forkedHeld(t *testing.T, base *agentRig, forks int) (*heldRig, string) {
	t.Helper()

	rig := newHeldRig(t, base, "21")
	rig.failsInParent(forks)

	// A fork refuses a changed file, so the forks run on the file of the first run.
	require.NoError(t, os.WriteFile(rig.file, []byte(rig.flow), 0o600))

	last := testRun
	for range forks {
		last = rig.forkAt(t, last, "command#2")
	}

	rig.write(t)

	return rig, last
}

// openFork forks the failed first run while its child runs, and returns the fork when the engine has taken it.
func openFork(t *testing.T, rig *heldRig) string {
	t.Helper()

	// The engine ends a fork of a changed file, and an ended run holds no child.
	require.NoError(t, os.WriteFile(rig.file, []byte(rig.flow), 0o600))

	rig.failsInParent(0)
	fork, err := rig.client.Fork(ForkRequest{Run: testRun, Step: "command#2"})
	require.NoError(t, err)

	waitOn(t, condition(func() bool { return rig.status(t, fork) == dbos.WorkflowStatusPending }))

	return fork
}

// TestCancelFork_ACancelOfAForkStopsTheChildThatItsResumeOpened has a child that failed. The resume of the last run of the line opens it again, and the user cancels the item while it runs.
func TestCancelFork_ACancelOfAForkStopsTheChildThatItsResumeOpened(t *testing.T) {
	t.Parallel()

	eachForkCount(t, func(t *testing.T, base *agentRig, forks int) {
		t.Helper()

		again := newAgainRig(t, base, nil)
		held, free := make(chan struct{}), make(chan struct{})

		var (
			mu    sync.Mutex
			calls int
		)

		again.h.commands.before = func(ctx context.Context, q CommandRequest) error {
			err := again.command(ctx, q)
			if q.Item != "21" {
				return err
			}

			mu.Lock()
			calls++
			call := calls
			mu.Unlock()

			switch call {
			case 1:
				return errors.Join(err, errFake)
			case 2:
				close(held)
				<-free
			}

			return err
		}

		body := "runs = spawn(items = [\"21\"], entry = \"w\")\ncommand(name = \"mid\", run = [\"mid\"])\ndone = gather(runs, failure = \"return\")\n" + fmt.Sprintf(staleFail, "done")
		rig := &staleRig{againRig: again, flow: bodyFlow(body) + staleWorker}
		rig.engine, rig.client, rig.file = again.fails(t, rig.flow, "")
		t.Cleanup(func() { close(free) })

		last := testRun
		for range forks {
			last = rig.forkAt(t, last, "command:mid")
		}

		require.NoError(t, rig.client.Resume(testItem))
		receive(t, held)
		require.Equal(t, dbos.WorkflowStatusPending, rig.status(t, childOne), "the resume opened the child again")

		require.NoError(t, rig.client.Cancel(testItem))

		require.Equal(t, dbos.WorkflowStatusCancelled, rig.status(t, last))
		require.Equal(t, dbos.WorkflowStatusCancelled, rig.status(t, childOne))
	})
}

func TestCancelFork_ACancelOfAFailedForkStopsTheChildThatStillRuns(t *testing.T) {
	t.Parallel()

	eachForkCount(t, func(t *testing.T, base *agentRig, forks int) {
		t.Helper()

		rig, _ := forkedHeld(t, base, forks)
		defer close(rig.free)

		require.NoError(t, rig.client.Cancel(testItem))
		require.Equal(t, dbos.WorkflowStatusCancelled, rig.status(t, childOne))
	})
}

// TestCancelFork_ASecondCancelReachesTheChildThatTheFirstLeftOpen has a cancel that stopped after the run itself.
func TestCancelFork_ASecondCancelReachesTheChildThatTheFirstLeftOpen(t *testing.T) {
	t.Parallel()

	eachForkCount(t, func(t *testing.T, base *agentRig, forks int) {
		t.Helper()

		rig, last := forkedHeld(t, base, forks)
		defer close(rig.free)

		rig.failsInParent(0)
		require.NoError(t, rig.client.Resume(testItem))
		require.NoError(t, dbos.CancelWorkflow(rig.client.flow, last))
		require.Equal(t, dbos.WorkflowStatusPending, rig.status(t, childOne))

		require.NoError(t, rig.client.Cancel(testItem))
		require.Equal(t, dbos.WorkflowStatusCancelled, rig.status(t, childOne))
		require.ErrorIs(t, rig.client.Cancel(testItem), ErrWrongState, "nothing is left to cancel")
	})
}

func TestCancelFork_ANewFileIsRefusedBesideAChildThatTheSourceStarted(t *testing.T) {
	t.Parallel()

	eachForkCount(t, func(t *testing.T, base *agentRig, forks int) {
		t.Helper()

		rig, last := forkedHeld(t, base, forks)

		release := sync.OnceFunc(func() { close(rig.free) })
		defer release()

		err := rig.client.ResumeOnThisFile(testItem)
		require.ErrorContains(t, err, strings.Replace(rig.refusal(), testRun, last, 1))

		below, err := rig.client.rowsUnder(last)
		require.NoError(t, err)
		require.Len(t, below, 1, "the tree holds the child one time, also when the run itself started it")

		require.NoError(t, rig.client.Cancel("21"))
		release()
		require.Error(t, rig.ends(t, childOne))
		require.NoError(t, rig.client.ResumeOnThisFile(testItem))
		require.NoError(t, rig.ends(t, last))
		rig.onNewFile(t, "21")
	})
}

// TestCancelFork_ACancelLeavesAChildThatAnOpenForkHolds cancels the first run while its fork waits for the child that both hold.
func TestCancelFork_ACancelLeavesAChildThatAnOpenForkHolds(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newHeldRig(t, base, "21")
		defer close(rig.free)

		fork := openFork(t, rig)

		below, err := rig.client.rowsUnder(fork)
		require.NoError(t, err)
		require.Len(t, below, 1, "an open run lists the child that it holds, as a move of it needs")

		require.NoError(t, rig.client.CancelRun(testRun))
		require.Equal(t, dbos.WorkflowStatusPending, rig.status(t, childOne), "the open fork holds the child")
		require.ErrorIs(t, rig.client.CancelRun(testRun), ErrWrongState, "the cancel has nothing left to stop")
		require.Equal(t, dbos.WorkflowStatusPending, rig.status(t, childOne))

		require.NoError(t, rig.client.CancelRun(fork))
		require.Equal(t, dbos.WorkflowStatusCancelled, rig.status(t, childOne), "no open run holds the child")
	})
}

// TestCancelFork_AFailedReadOfTheStoreIsAnError fails each read in turn of a cancel of a run that a fork shares, of the walk under the fork, and of the note of a move of the fork.
func TestCancelFork_AFailedReadOfTheStoreIsAnError(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newHeldRig(t, base, "21")
		defer close(rig.free)

		fork := openFork(t, rig)

		row, err := rig.client.row(fork)
		require.NoError(t, err)

		walks := map[string]func() error{
			"cancel": func() error { return rig.client.cancelTree(testRun) },
			"walk": func() error {
				_, err := rig.client.rowsUnder(fork)

				return err
			},
			"move": func() error {
				_, err := rig.client.nextNote(row, nil, nil, true)

				return err
			},
		}

		flow := rig.client.flow
		defer func() { rig.client.flow = flow }()

		for name, walk := range walks {
			for at := 1; ; at++ {
				read := &failingRead{Context: rig.engine.ctx, at: at}
				rig.client.flow = read

				err := walk()
				if read.seen < at {
					require.NoError(t, err, name)

					break
				}

				require.ErrorContains(t, err, "the store failed", "%s, read %d", name, at)
			}
		}
	})
}

// TestCancelFork_ACancelOfOneForkLeavesAChildThatAnotherForkHolds cancels a failed fork while a second fork of the same run is open.
func TestCancelFork_ACancelOfOneForkLeavesAChildThatAnotherForkHolds(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig, first := forkedHeld(t, base, 1)
		defer close(rig.free)

		second := openFork(t, rig)

		require.NoError(t, rig.client.CancelRun(first))
		require.Equal(t, dbos.WorkflowStatusPending, rig.status(t, childOne), "the second fork holds the child")

		require.NoError(t, rig.client.CancelRun(second))
		require.Equal(t, dbos.WorkflowStatusCancelled, rig.status(t, childOne))
	})
}

// TestCancelFork_AForkThatHasNotReachedTheStartHoldsNoChild forks before the spawn and keeps the fork in its first command.
func TestCancelFork_AForkThatHasNotReachedTheStartHoldsNoChild(t *testing.T) {
	t.Parallel()
	forkBeforeTheStart(t, false)
}

// TestCancelFork_ACancelLeavesAChildThatAForkJoined forks before the spawn, so the fork copies no record of the child and joins it when it reaches the spawn.
func TestCancelFork_ACancelLeavesAChildThatAForkJoined(t *testing.T) {
	t.Parallel()
	forkBeforeTheStart(t, true)
}

// forkBeforeTheStart forks the failed run before its spawn and cancels that run. A fork that joins reaches the spawn first.
func forkBeforeTheStart(t *testing.T, joins bool) {
	t.Helper()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		again := newAgainRig(t, base, nil)
		again.childFails[testItem] = 1

		free, stay := make(chan struct{}), make(chan struct{})
		hold := holdCommand(again, free)

		var (
			mu   sync.Mutex
			pres int
		)

		again.h.commands.before = func(ctx context.Context, q CommandRequest) error {
			if q.Run[0] != "pre" {
				return hold(ctx, q)
			}

			mu.Lock()
			pres++
			call := pres
			mu.Unlock()

			if call > 1 && !joins {
				<-stay
			}

			return again.command(ctx, q)
		}

		body := "command(name = \"pre\", run = [\"pre\"])\nruns = spawn(items = [\"21\"], entry = \"w\")\ncommand(run = [\"wait\"])\n" + staleOwn + "done = gather(runs, failure = \"return\")\n"
		rig := &staleRig{againRig: again, flow: bodyFlow(body) + strings.Replace(staleWorker, "child", "hold", 1)}
		rig.engine, rig.client, rig.file = again.fails(t, rig.flow, "")

		defer close(free)
		defer close(stay)

		fork, err := rig.client.Fork(ForkRequest{Run: testRun, Step: "command:pre#1"})
		require.NoError(t, err)

		want := dbos.WorkflowStatusCancelled

		if joins {
			want = dbos.WorkflowStatusPending

			waitOn(t, condition(func() bool {
				steps, err := dbos.GetWorkflowSteps(rig.client.flow, fork)

				return err == nil && slices.ContainsFunc(steps, func(step dbos.StepInfo) bool { return step.ChildWorkflowID == childOne })
			}))
		}

		require.NoError(t, rig.client.CancelRun(testRun))
		require.Equal(t, want, rig.status(t, childOne))
	})
}

// TestCancelFork_AMoveOpensAgainAChildThatTheForkHasNotReached moves an open fork while no engine runs. The child that the first run started is open, and the fork holds no record of it.
func TestCancelFork_AMoveOpensAgainAChildThatTheForkHasNotReached(t *testing.T) {
	t.Parallel()
	moveAForkBeforeTheStart(t, false)
}

// TestCancelFork_AMoveLeavesAChildThatTheUserCanceled cancels the child by hand before the fork, so the move cancels no child.
func TestCancelFork_AMoveLeavesAChildThatTheUserCanceled(t *testing.T) {
	t.Parallel()
	moveAForkBeforeTheStart(t, true)
}

// moveAForkBeforeTheStart moves an open fork that holds no record of the child. byHand cancels the child before the fork.
func moveAForkBeforeTheStart(t *testing.T, byHand bool) {
	t.Helper()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		again := newAgainRig(t, base, nil)
		again.childFails[testItem] = 1

		held := make(chan struct{})

		var once sync.Once

		again.h.commands.before = func(ctx context.Context, q CommandRequest) error {
			first := false
			if q.Run[0] == "hold" {
				once.Do(func() { first = true })
			}

			switch {
			case first:
				close(held)
				<-ctx.Done()

				return ctx.Err()
			case q.Run[0] == "wait":
				<-held
			}

			return again.command(ctx, q)
		}

		body := "runs = spawn(items = [\"21\"], entry = \"w\")\ncommand(run = [\"wait\"])\n" + staleOwn + "done = gather(runs, failure = \"return\")\n" + fmt.Sprintf(staleFail, "done")
		rig := &staleRig{againRig: again, flow: bodyFlow(body) + strings.Replace(staleWorker, "child", "hold", 1)}
		rig.engine, rig.client, rig.file = again.fails(t, rig.flow, "")
		require.NoError(t, rig.engine.Shutdown(t.Context()))
		require.Equal(t, dbos.WorkflowStatusPending, rig.status(t, childOne))

		want := dbos.WorkflowStatusSuccess

		if byHand {
			want = dbos.WorkflowStatusCancelled

			require.NoError(t, rig.client.Cancel("21"))
		}

		fork, err := rig.client.Fork(ForkRequest{Run: testRun, Step: "spawn#1"})
		require.NoError(t, err)

		rig.write(t)
		require.NoError(t, rig.client.ResumeOnThisFile(testItem))

		rig.engine = rig.h.engine(t)
		require.NoError(t, rig.ends(t, fork))

		if !byHand {
			require.NoError(t, rig.ends(t, childOne))
		}

		require.Equal(t, want, rig.status(t, childOne))
	})
}
