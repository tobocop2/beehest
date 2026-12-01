package flow

import (
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// whileOwnersLockHeld holds the owners lock as another process does, runs call in a goroutine and waits until the goroutine waits for the lock inside caller.
// during runs while the lock is held, then the lock goes free and call must end.
func whileOwnersLockHeld(t *testing.T, dir, caller string, call func() error, during func()) {
	t.Helper()

	held := lockFile(dir, ownersLockName)
	require.NoError(t, held.Lock())

	done := make(chan error, 1)

	go func() { done <- call() }()

	soon(t, func() bool { return isClosedErr(done) || waitsForOwnersLock("whileOwnersLockHeld", caller) }, caller+" waits for the owners lock or ends")
	require.False(t, isClosedErr(done), caller+" ended while another process held the owners lock")

	during()

	require.NoError(t, held.Unlock())
	require.NoError(t, receive(t, done))
}

func TestForgetAttempt_TheClearWaitsForAProcessThatHoldsTheOwnersLock(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)
	startOpenRun(t, harness, engine, testItem, testProject)
	require.NoError(t, markCancel(engine.ctx, testRun, cancelMark{ItemInput: itemMark().ItemInput, Owner: "owner-2"}))

	forget := func() error { return forgetAttempt(engine.ctx, engine.dir, testRun, "owner-2") }
	stillMarked := func() {
		assert.True(t, markedOn(t, engine.ctx, testRun), "the clear ran while another process held the owners lock")
	}

	whileOwnersLockHeld(t, engine.dir, "forgetAttempt", forget, stillMarked)

	assert.False(t, markedOn(t, engine.ctx, testRun), "the clear ran once the lock was free")
}

func TestSweepOne_TheClearWaitsForAProcessThatHoldsTheOwnersLock(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)
	startOpenRun(t, harness, engine, testItem, testProject)
	require.NoError(t, markCancel(engine.ctx, testRun, cancelMark{ItemInput: itemMark().ItemInput, Owner: "owner-2"}))

	// A start drops the mark of a run that is open and not canceled, so the sweep clears it under the lock.
	sweep := func() error {
		engine.sweepOne(t.Context(), &attempt{id: testRun, in: itemMark().ItemInput, owner: "owner-2"}, true)

		return nil
	}
	stillMarked := func() {
		assert.True(t, markedOn(t, engine.ctx, testRun), "the sweep cleared the mark while another process held the owners lock")
	}

	whileOwnersLockHeld(t, engine.dir, "sweepOne", sweep, stillMarked)

	assert.False(t, markedOn(t, engine.ctx, testRun), "the sweep cleared the mark once the lock was free")
}

func TestDropOverlay_TheRewriteWaitsForAProcessThatHoldsTheOwnersLockAndKeepsTheMark(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)
	client := harness.client(t, testVersion)
	startOpenRun(t, harness, engine, testItem, testProject)

	rewrite := func() error { return client.dropOverlay(testRun, runID(testItem, 2)) }
	// The test plays a cancel that sets its mark between the read and the write of the rewrite: it holds the lock, so the rewrite reads after it.
	cancelSetsItsMark := func() {
		require.NoError(t, markCancel(engine.ctx, testRun, itemMark()))
	}

	whileOwnersLockHeld(t, engine.dir, "dropOverlay", rewrite, cancelSetsItsMark)

	assert.True(t, markedOn(t, engine.ctx, testRun), "the mark that a cancel set while the rewrite waited is kept")
}

func TestEngineForgetAttempt_TheClearOutlivesAStopOfTheEngine(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)
	startOpenRun(t, harness, engine, testItem, testProject)
	require.NoError(t, markCancel(engine.ctx, testRun, cancelMark{ItemInput: itemMark().ItemInput, Owner: "owner-2"}))

	// The stopped engine is a second value on the same store: the running engine keeps its context, because its workflows read it.
	stopped, stop := dbos.WithCancel(engine.ctx)
	stoppedEngine := &Engine{ctx: stopped, dir: engine.dir, logger: engine.logger}

	stop()
	stoppedEngine.forgetAttempt(testRun, "owner-2")

	assert.False(t, markedOn(t, engine.ctx, testRun), "the clear of a stopped engine reached the store")
}
