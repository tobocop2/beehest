package flow

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// roundChain is what one run of the round item came to: its error, and the pass runs that its chain ran, in the order of their numbers.
type roundChain struct {
	err    error
	passes []RunInfo
	// result is what the run of the round item itself came to, which is pass 0. The result of the last pass is in passes.
	result ItemResult
}

// roundBaseOf is the base of the round setting of the project of the rig.
func (r *roundRig) roundBaseOf(t *testing.T) string {
	t.Helper()

	settings, found := r.project.Vars["round"].(map[string]any)
	require.True(t, found, "the project of the rig has no round setting")

	base, isText := settings["base"].(string)
	require.True(t, isText && base != "", "the round setting has no base")

	return base
}

// runRoundItem starts an engine and runs the round item round/<base> of the round setting, then follows the chain of passes that its end starts.
func (r *roundRig) runRoundItem(t *testing.T) roundChain {
	t.Helper()

	engine := r.engine(t)
	r.last = engine

	return r.followRoundItem(t, engine)
}

// continueRoundItem runs the round item again on the engine of the last run, as `beehest round continue` does: a new run of the round item, then its chain.
func (r *roundRig) continueRoundItem(t *testing.T) roundChain {
	t.Helper()

	require.NotNil(t, r.last, "a continue follows a run of the round item")

	return r.followRoundItem(t, r.last)
}

// followRoundItem runs the round item once, then waits until no pass of the round runs. The owner loop answers the waits of the passes on the way.
// It returns the passes that this run of the round item started.
func (r *roundRig) followRoundItem(t *testing.T, engine *Engine) roundChain {
	t.Helper()

	base := r.roundBaseOf(t)
	r.item = model.RoundItem(base)
	client := r.h.client(t, testVersion)
	known := passRunsOf(t, client, base)

	done := make(chan runOutcome, 1)

	go func() {
		result, err := engine.runEntry(r.item, testProject, r.file, r.entry, modeOff())
		done <- runOutcome{result: result, err: err}
	}()

	owner := &answering{}

	out := waitOn(t, waiting[runOutcome]{what: "the run of the round item to end", ch: done, wake: r.h.wake, settling: owner.due, read: func() (runOutcome, bool, error) {
		r.answerOnce(t, client, owner)

		return runOutcome{}, false, nil
	}})

	if out.err != nil {
		return roundChain{err: out.err}
	}

	// A pass that ends has started the pass after it in its end step, so a status with no pass that runs holds the whole chain.
	waitOn(t, waiting[struct{}]{what: "the chain of passes to end", wake: r.h.wake, read: func() (struct{}, bool, error) {
		r.answerOnce(t, client, owner)

		return struct{}{}, !slices.ContainsFunc(passRunsOf(t, client, base), func(info RunInfo) bool { return info.State == runRunning || info.State == runQueued }), nil
	}})

	started := slices.DeleteFunc(passRunsOf(t, client, base), func(info RunInfo) bool {
		return slices.ContainsFunc(known, func(old RunInfo) bool { return old.ID == info.ID })
	})

	return roundChain{passes: started, result: out.result}
}

// passRunsOf lists the pass runs of the base that the status shows, ordered by round and number.
func passRunsOf(t *testing.T, client *Client, base string) []RunInfo {
	t.Helper()

	infos, err := client.Status()
	require.NoError(t, err)

	passes := slices.DeleteFunc(infos, func(info RunInfo) bool { return !passOfBase(base, info.ID) })
	slices.SortFunc(passes, func(a, b RunInfo) int {
		roundA, numberA, _ := passOfRun(a.ID)
		roundB, numberB, _ := passOfRun(b.ID)

		if roundA != roundB {
			return roundA - roundB
		}

		return numberA - numberB
	})

	return passes
}
