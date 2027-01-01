package flow

import (
	"errors"
	"slices"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

var errNoRoundSetting = errors.New("the round setting has no base")

// roundChain is what one run of the round item came to: its error, and the pass runs that its chain ran, in the order of their numbers.
type roundChain struct {
	err    error
	passes []RunInfo
	// result is what the run of the round item itself came to, which is pass 0. The result of the last pass is in passes.
	result ItemResult
}

// roundBase is the base of the round setting of the project of the rig.
func (r *roundRig) roundBase() (string, error) {
	settings, found := r.project.Vars["round"].(map[string]any)
	if !found {
		return "", errNoRoundSetting
	}

	base, isText := settings["base"].(string)
	if !isText || base == "" {
		return "", errNoRoundSetting
	}

	return base, nil
}

// roundBaseOf is roundBase for a test: it fails the test when the setting or its base is missing.
func (r *roundRig) roundBaseOf(t *testing.T) string {
	t.Helper()

	base, err := r.roundBase()
	require.NoError(t, err, "the round setting of the project of the rig has no base")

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

	return r.followBase(t, engine, r.roundBaseOf(t))
}

// followBase is followRoundItem for the round item of the base named, which a test gives when the round setting has no base or another one.
func (r *roundRig) followBase(t *testing.T, engine *Engine, base string) roundChain {
	t.Helper()

	return r.followKey(t, engine, model.RoundItem(base), base)
}

// followKey is followBase for the round item `item`, whose passes carry the key `key`: the base of a round, or the stream and the base of a stream.
func (r *roundRig) followKey(t *testing.T, engine *Engine, item, key string) roundChain {
	t.Helper()

	base := key
	r.item = item
	client := r.h.client(t, testVersion)
	known := passRunsOf(t, client, base)

	done := make(chan runOutcome, 1)

	go func() {
		result, err := engine.runEntry(r.item, testProject, r.file, r.entry, modeOff())
		done <- runOutcome{result: result, err: err}
	}()

	owner := &answering{}

	out := waitOn(t, waiting[runOutcome]{what: "the run of the round item to end", ch: done, wake: r.h.wake, settling: owner.due, steps: storeSteps(client.flow), read: func() (runOutcome, bool, error) {
		r.answerOnce(t, askingClient{client}, owner)

		return runOutcome{}, false, nil
	}})

	if out.err != nil {
		return roundChain{err: out.err}
	}

	r.awaitChain(t, client, owner, base)

	started := slices.DeleteFunc(passRunsOf(t, client, base), func(info RunInfo) bool {
		return slices.ContainsFunc(known, func(old RunInfo) bool { return old.ID == info.ID })
	})

	return roundChain{passes: started, result: out.result}
}

// awaitChain waits until no pass of the round runs. A pass that ends has started the pass after it in its end step, so a status with no pass that runs holds the whole chain. The owner loop answers the waits on the way.
func (r *roundRig) awaitChain(t *testing.T, client *Client, owner *answering, base string) {
	t.Helper()

	waitOn(t, r.chainWait(t, client, owner, base))
}

// chainWait is the wait of awaitChain. It reads the runs after each announce of a question, on every guard tick while an answer is due, and once every stallEvery otherwise.
// The guard counts the steps of every run of the store, so a chain that works slowly on a loaded host is not a hang.
func (r *roundRig) chainWait(t *testing.T, client *Client, owner *answering, base string) waiting[struct{}] {
	t.Helper()

	return waiting[struct{}]{what: "the chain of passes to end", wake: r.h.wake, settling: owner.due, steps: func() (int, error) { return stepsOfStore(client.flow) }, read: func() (struct{}, bool, error) {
		r.answerOnce(t, askingClient{client}, owner)

		return struct{}{}, !chainRuns(t, client, base), nil
	}}
}

// chainRuns reports whether a pass of the base runs or waits for its turn.
func chainRuns(t *testing.T, client *Client, base string) bool {
	t.Helper()

	rows, err := askingClient{client}.itemRows()
	require.NoError(t, err)

	return slices.ContainsFunc(rows, func(row dbos.WorkflowStatus) bool {
		state := stateOf(row.Status)

		return passOfBase(base, row.ID) && (state == runRunning || state == runQueued)
	})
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
