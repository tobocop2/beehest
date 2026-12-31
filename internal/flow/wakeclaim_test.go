package flow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// wakeSleep is how long the machine sleeps in the wake tests: longer than the claim lease.
const wakeSleep = 10 * time.Minute

func TestClaim_ARenewalThatWorksRightAfterAWakeKeepsTheClaim(t *testing.T) {
	t.Parallel()

	run := runTimed(t, nil)

	run.clock.sleep(wakeSleep)
	run.engine.beatClaims()

	require.NotEmpty(t, run.engine.holds.snapshot(), "the store row is still ours and the first renewal worked, so the claim stays")
	assert.Len(t, run.harness.beats.seen(), 1, "the first tick after the wake asks the store before it decides")
	assert.True(t, alive(run.agent))

	run.clock.advance(10 * time.Second)

	_, err := run.engine.claimed(testRun, testItem, testProject)
	require.NoError(t, err, "a read of the claim after the renewal trusts it")

	run.engine.beatClaims()
	require.NotEmpty(t, run.engine.holds.snapshot(), "the next tick renews the claim again")

	run.finish()
	require.NoError(t, receive(t, run.done).err)
}

func TestClaim_ARenewalThatFailsRightAfterAWakeGivesUpTheClaim(t *testing.T) {
	t.Parallel()

	run := runTimed(t, nil)

	run.harness.beats.fail(testOwner+testItem, "", errFake)
	run.clock.sleep(wakeSleep)
	run.engine.beatClaims()

	requireDies(t, run.agent)

	outcome := receive(t, run.done)
	require.ErrorIs(t, outcome.err, errClaimLost)
	assert.Empty(t, run.engine.holds.snapshot())
}

func TestClaim_AnotherEngineHoldingTheRowRightAfterAWakeTakesTheClaim(t *testing.T) {
	t.Parallel()

	run := runTimed(t, nil)

	run.harness.beats.fail(testOwner+testItem, "heartbeat for session-x failed: it holds no claim row", nil)
	run.clock.sleep(wakeSleep)
	run.engine.beatClaims()

	requireDies(t, run.agent)

	outcome := receive(t, run.done)
	require.ErrorIs(t, outcome.err, errClaimLost)
	assert.Empty(t, run.engine.holds.snapshot())
}
