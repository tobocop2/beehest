package flow

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// trustLeft is the trust that the test leaves to the claim of its run.
const trustLeft = 8 * time.Second

func TestRig_ARunThatOutlastsTheTrustInItsClaimKeepsIt(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.agents.gate = make(chan struct{})
	finish := sync.OnceFunc(func() { close(harness.agents.gate) })
	t.Cleanup(finish)

	engine := harness.engine(t)
	done := runInBackground(engine, testItem)
	run := runOfEngine(t, engine)
	waitOn(t, waiting[struct{}]{what: "the agent to run", run: run, read: func() (struct{}, bool, error) { return struct{}{}, harness.agents.running() == 1, nil }})

	claims := engine.holds.snapshot()
	require.Len(t, claims, 1)

	// The last renewal is now as old as the one of a run that no tick renewed, less trustLeft.
	old := time.Now().Add(trustLeft - trustLimit)

	var held *attempt
	for a := range claims {
		held = a
	}

	engine.trust(held, old, old.Round(0))

	row := waitOn(t, waiting[claimHold]{what: "a renewal of the claim, or its end", run: run, read: func() (claimHold, bool, error) {
		engine.holds.mu.Lock()
		defer engine.holds.mu.Unlock()

		row := engine.holds.rows[held]

		return row, row.lost != "" || row.renewed.After(old), nil
	}})
	require.Empty(t, row.lost)

	finish()
	require.NoError(t, receive(t, done).err)
}
