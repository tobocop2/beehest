package flow

import (
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

// askOnlyFlow is a run that stays open until somebody answers it.
const askOnlyFlow = "def main(item):\n    wait(name = \"ask\", question = \"What now?\")\n"

// passThatEnded is a round whose pass 1 a start found and that ended since, with a newer attempt of the item open. It returns the newer attempt.
func passThatEnded(t *testing.T, w waitingPass) string {
	t.Helper()

	endRound(t, w)

	newer := runID(testRound, 2)
	startUnder(t, w.h, w.engine, testRound, newer)
	pollRunState(t, w.client, newer, runRunning)

	return newer
}

// attemptThatStillEnds is a round item whose attempt 1 is open while its first pass is open already. It returns the pass and the attempt.
func attemptThatStillEnds(t *testing.T) (waitingPass, string) {
	t.Helper()

	h := roundOfNoRepository(t)
	h.flowIs(t, askOnlyFlow)
	engine := h.engine(t)
	client := h.client(t, testVersion)
	attempt, pass := runID(testRound, 1), passID(testRoundBase, 1, 1)

	startUnder(t, h, engine, testRound, attempt)
	pollRunState(t, client, attempt, runRunning)
	startUnder(t, h, engine, testRound, pass)
	pollRunState(t, client, pass, runRunning)

	return waitingPass{h: h, engine: engine, client: client, pass: pass}, attempt
}

// A start that names a run waits for that run, so no policy of the start lets it cancel another run of the item.
func TestRunContinues_AStartThatNamesARunCancelsNoOtherRun(t *testing.T) {
	t.Parallel()

	moments := map[string]func(*testing.T) (waitingPass, string){
		"the pass ended and a newer attempt is open": func(t *testing.T) (waitingPass, string) {
			t.Helper()

			w := openWaitingPass(t)
			w.h.flowIs(t, askOnlyFlow)

			return w, passThatEnded(t, w)
		},
		"attempt 1 still ends and its first pass is open": attemptThatStillEnds,
	}
	callers := map[string]func(*testing.T, waitingPass, ItemInput) (dbos.WorkflowHandle[ItemResult], error){
		"the join of the client": func(t *testing.T, w waitingPass, in ItemInput) (dbos.WorkflowHandle[ItemResult], error) {
			t.Helper()

			return w.client.planAndHandle(t.Context(), in)
		},
		"the start of the engine": func(_ *testing.T, w waitingPass, in ItemInput) (dbos.WorkflowHandle[ItemResult], error) {
			return w.engine.handleFor(in)
		},
	}

	for moment, arrange := range moments {
		for caller, start := range callers {
			for _, onOpen := range []workflow.OnOpen{workflow.OnOpenJoin, workflow.OnOpenReplace} {
				t.Run(moment+", "+caller+", on open "+string(onOpen), func(t *testing.T) {
					t.Parallel()

					w, other := arrange(t)
					attempts := len(rowsOf(t, w.client, testRound))
					in, err := pinnedInput(w.engine.checker, testRound, testProject, writeFlow(t, askOnlyFlow), modeOff(), RunContinues(w.pass), RunOnOpen(onOpen))
					require.NoError(t, err)

					handle, err := start(t, w, in)

					require.NoError(t, err)
					assert.Equal(t, w.pass, handle.GetWorkflowID(), "the start waits for the run that it names")
					assert.Equal(t, runRunning, stateOfRun(t, w.client, other), "the other run stays open")
					assert.Len(t, rowsOf(t, w.client, testRound), attempts, "no attempt starts")
				})
			}
		}
	}
}

// A join of an open pass needs no equal config, and a replace that names the pass is such a join.
func TestRunContinues_AReplaceThatNamesAPassJoinsUnderAnotherConfig(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	h.opts.ConfigDigest = engineDigest
	engine := openPassOne(t, h, writeFlow(t, updateFlow))
	client := clientOfConfig(t, h, otherDigest)
	pass := passID(testRoundBase, 1, 1)

	in, err := pinnedInput(engine.checker, testRound, testProject, writeFlow(t, updateFlow), modeOff(), RunContinues(pass), RunOnOpen(workflow.OnOpenReplace))
	require.NoError(t, err)

	handle, err := client.planAndHandle(t.Context(), in)

	require.NoError(t, err)
	assert.Equal(t, pass, handle.GetWorkflowID())
}
