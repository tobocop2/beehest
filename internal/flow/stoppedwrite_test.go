package flow

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// timedOutWithPartialCost is a run that a timeout stopped after its CLI reported only a part of its cost.
func timedOutWithPartialCost(partial float64) agent.Result {
	return agent.Result{Outcome: agent.OutcomeTimedOut, Session: "s", Spend: agent.Spend{Cost: partial, Partial: true}}
}

// costWriteHold is a transaction that holds up each write of a row of the spend table, until release.
type costWriteHold struct {
	t  *testing.T
	tx *sql.Tx
}

func holdCostWrites(t *testing.T, engine *Engine) *costWriteHold {
	t.Helper()

	// The transaction outlives the context of the agent run that starts it.
	tx, err := engine.ledger.DB().BeginTx(context.Background(), nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := tx.Rollback(); !errors.Is(err, sql.ErrTxDone) {
			assert.NoError(t, err)
		}
	})

	_, err = tx.ExecContext(t.Context(), `UPDATE spend SET cost = cost`)
	require.NoError(t, err)

	return &costWriteHold{t: t, tx: tx}
}

func (h *costWriteHold) release() { require.NoError(h.t, h.tx.Rollback()) }

// bothCostSums reads both sums of the run of the test item.
func bothCostSums(t *testing.T, engine *Engine) (tree, week ledger.Sum) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	tree, err := engine.ledger.TreeSpend(ctx, runID(testItem, 1))
	require.NoError(t, err)

	week, err = engine.ledger.SpendSince(ctx, time.Now().Add(-time.Hour))
	require.NoError(t, err)

	return tree, week
}

// heldTimeout is an agent step with a cap of 5 dollars whose run a timeout stopped, and whose end write is held up.
type heldTimeout struct {
	engine *Engine
	held   *costWriteHold
	log    *bytes.Buffer
	ran    chan error
}

func startHeldTimeout(t *testing.T, database config.Database, partial float64) *heldTimeout {
	t.Helper()

	rig := newAgentRig(t)
	rig.h.opts.Database = database
	engine := rig.h.engine(t)
	engine.maxBudget = 5

	run := &heldTimeout{engine: engine, log: &bytes.Buffer{}, ran: make(chan error, 1)}
	engine.logger = newLogger(run.log, runRedactor(nil))
	held := make(chan *costWriteHold, 1)
	rig.h.agents.result = func(AgentRequest) agent.Result {
		held <- holdCostWrites(t, engine)

		return timedOutWithPartialCost(partial)
	}
	path := flowFile(t, costFlow, "x")

	go func() {
		_, err := engine.RunFile(testItem, testProject, path, RunSandbox(rig.sandbox))
		run.ran <- err
	}()

	select {
	case run.held = <-held:
	case err := <-run.ran:
		t.Fatalf("the run ended before its agent ran: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("the agent did not run")
	}

	return run
}

// assertBothSumsBecome waits until the tree sum and the week sum are want. It fails at once when a sum holds the partial cost.
func (r *heldTimeout) assertBothSumsBecome(t *testing.T, partial float64, want ledger.Sum) {
	t.Helper()

	for range 2000 {
		tree, week := bothCostSums(t, r.engine)
		if partial < want.Dollars {
			require.NotEqual(t, partial, tree.Dollars, "a sum holds the partial cost")
			require.NotEqual(t, partial, week.Dollars, "a sum holds the partial cost")
		}

		if assert.ObjectsAreEqual(want, tree) && assert.ObjectsAreEqual(want, week) {
			return
		}

		time.Sleep(5 * time.Millisecond)
	}

	tree, week := bothCostSums(t, r.engine)
	t.Fatalf("tree %+v and week %+v, want %+v", tree, week, want)
}

func TestSpend_AStepThatATimeoutStoppedCountsItsSettledCostWhileTheEndWriteIsBlocked(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ partial, want float64 }{
		"a partial cost below the cap counts at the cap": {partial: 1, want: 5},
		"a partial cost above the cap stays":             {partial: 7, want: 7},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
				t.Helper()

				run := startHeldTimeout(t, database, c.partial)
				want := ledger.Sum{Dollars: c.want}

				run.assertBothSumsBecome(t, c.partial, want)
				run.held.release()
				require.Error(t, <-run.ran, "a step that a timeout stopped fails its run")

				tree, week := bothCostSums(t, run.engine)
				assert.Equal(t, want, tree)
				assert.Equal(t, want, week)
			})
		})
	}
}

func TestSpend_AStepThatATimeoutStoppedKeepsItsCapWhenTheEndWriteReachesTheLimit(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		run := startHeldTimeout(t, database, 7)
		run.assertBothSumsBecome(t, 7, ledger.Sum{Dollars: 7})

		select {
		case err := <-run.ran:
			require.Error(t, err, "a step that a timeout stopped fails its run")
		case <-time.After(time.Minute):
			t.Fatal("the run did not end while its end write was blocked")
		}

		run.held.release()

		tree, week := bothCostSums(t, run.engine)
		assert.Equal(t, ledger.Sum{Dollars: 5, Rough: 5}, tree)
		assert.Equal(t, tree, week)
		assert.Contains(t, run.log.String(), "cannot set the cost of the agent call")
		assert.Contains(t, run.log.String(), "step=agent:a")
	})
}

func TestSpend_TheEngineStopsInTimeWhileTheEndWriteOfAStoppedStepIsBlocked(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		run := startHeldTimeout(t, database, 7)
		run.assertBothSumsBecome(t, 7, ledger.Sum{Dollars: 7})

		stopped := make(chan error, 1)

		go func() { stopped <- run.engine.Shutdown(context.Background()) }()

		select {
		case err := <-stopped:
			// The run still waits for its write, so the stop says that it did not wait for the run to its end.
			require.ErrorContains(t, err, "shutdown timed out after 10s waiting for: workflows")
			require.ErrorIs(t, err, errLeft)
		case <-time.After(15 * time.Second):
			assert.Fail(t, "the engine did not stop while the end write was blocked")
		}

		// The stop left the step at its write, and the step writes to the state folder until it ends. The folder is free after that.
		running, err := engineRuns(run.engine.dir, nil)
		require.NoError(t, err)
		assert.True(t, running, "the step can still write into the state folder")

		run.held.release()
		require.Error(t, <-run.ran, "a step that a timeout stopped fails its run")

		soon(t, func() bool {
			running, err = engineRuns(run.engine.dir, nil)

			return err == nil && !running
		}, "the step has ended")

		// The cleanup of the rig stops the engine again, and the engine answers with the error of its first stop.
		run.engine.downErr = nil
	})
}

func TestSpend_APanicAfterATimeoutStoppedTheStepLeavesItsCap(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		rig := newAgentRig(t)
		rig.h.opts.Database = database
		engine := rig.h.engine(t)
		engine.maxBudget = 5

		var stopped atomic.Bool

		wall := engine.deps.Clock.Wall
		engine.deps.Clock.Wall = func() time.Time {
			if stopped.CompareAndSwap(true, false) {
				panic("the code after the stop panics") //nolint:forbidigo // stands for a panic of the code of the step
			}

			if wall == nil {
				return time.Now()
			}

			return wall()
		}
		rig.h.agents.result = func(AgentRequest) agent.Result {
			stopped.Store(true)

			return timedOutWithPartialCost(7)
		}

		_, err := engine.RunFile(testItem, testProject, flowFile(t, costFlow, "x"), RunSandbox(rig.sandbox))
		require.ErrorContains(t, err, "the code after the stop panics")

		tree, week := bothCostSums(t, engine)
		assert.Equal(t, ledger.Sum{Dollars: 5, Rough: 5}, tree)
		assert.Equal(t, tree, week)
	})
}
