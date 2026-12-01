package flow

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/roundsync"
	"github.com/tobocop2/beehest/internal/workflow"
)

// restartSpanFlow runs a round whose round item run asks for pass 1 with one more pass counted, and pass 1 waits for the owner.
const restartSpanFlow = `def main(item):
    p = round_pass()
    if p.number == 0:
        next_pass(seen = p.seen + 1, posted = p.posted + ["ran"])
        return None
    wait(name = "ask", question = "What now?")
`

// refusedSyncFlow runs a round in passes. Pass 0 clears the hold and notes what the record held. A pass with a hold ends. Any other pass syncs the trunk and carries the reason of the refusal as the hold of the next pass.
const refusedSyncFlow = `def main(item):
    p = round_pass()
    if p.number == 0:
        next_pass(seen = p.seen + 1, held = "", posted = p.posted + [p.held])
        return None
    if p.held != "":
        return None
    out = round_sync(base = "integration", trunk = "main", name = "sync")
    if out.state == "refused":
        next_pass(held = out.reason, seen = p.seen, posted = p.posted)
`

// refusingRounds answers the first sync with the refusal of the forge and each later sync with a current trunk, and keeps each request.
type refusingRounds struct {
	spyRounds

	mu   sync.Mutex
	asks []roundsync.Request
}

func (r *refusingRounds) Sync(_ context.Context, _ string, req roundsync.Request) (roundsync.Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.asks = append(r.asks, req)
	if len(r.asks) == 1 {
		return roundsync.Result{State: roundsync.Refused, Reason: roundsync.ReasonRefused}, nil
	}

	return roundsync.Result{State: roundsync.Current}, nil
}

func (r *refusingRounds) requests() []roundsync.Request {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.asks)
}

// roundStatusOf reads the status of round k of the base from the ledger of the engine.
func roundStatusOf(t *testing.T, engine *Engine, round int) ledger.RoundStatus {
	t.Helper()

	var status ledger.RoundStatus

	require.NoError(t, engine.ledger.DB().QueryRowContext(t.Context(), `SELECT status FROM rounds WHERE base = ? AND round = ?`, testRoundBase, round).Scan(&status))

	return status
}

// passDump describes each run of a pass of the round: its status, its error and its steps, for the message of a failed wait.
func passDump(t *testing.T, engine *Engine) string {
	t.Helper()

	rows, err := engine.store().List(dbos.WithFilterWorkflowIDPrefix(passPrefix))
	if err != nil {
		return "list the passes: " + err.Error()
	}

	var out strings.Builder

	for _, row := range rows {
		fmt.Fprintf(&out, "run %s status=%s error=%v\n", row.ID, row.Status, row.Error)

		steps, stepsErr := dbos.GetWorkflowSteps(engine.ctx, row.ID)
		if stepsErr != nil {
			out.WriteString("  steps: " + stepsErr.Error() + "\n")

			continue
		}

		for _, step := range steps {
			fmt.Fprintf(&out, "  step %d %s error=%v\n", step.StepID, step.StepName, step.Error)
		}
	}

	return out.String()
}

// shortOwnerWait makes each receive of a wait end after 20 ms and start again, so a canceled run that waits stops at once and not at the end of a window of seven days.
func shortOwnerWait(e *Engine) { e.deps.Clock.OwnerWait = 20 * time.Millisecond }

func TestRoundClose_APassThatSpansAnEngineRestartLeavesItsRecordAndSpendAndRoundTwoOpensANewRecordOnTheSameEngine(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	file := writeFlow(t, restartSpanFlow)
	first := h.engineWith(t, shortOwnerWait)
	_, err := first.RunFile(testRound, testProject, file, modeOff())
	require.NoError(t, err)
	require.True(t, waitUntil(func() bool {
		return slices.ContainsFunc(stepNamesOf(t, first, passID(testRoundBase, 1, 1)), func(name string) bool { return strings.HasPrefix(name, roundPassKind) })
	}), "pass 1 read its pass and waits for the owner")

	seedSpend(t, first, "c1", passID(testRoundBase, 1, 1), "21", time.Now(), 1.5)

	spent := spendRows(t, first)
	require.Len(t, spent, 1)

	recorded := passRow(t, first, 1, 1)
	require.Equal(t, ledger.Carried{Seen: 1, Posted: []string{"ran"}}, recorded.Carried, "pass 1 read the state that its round item run carried")
	require.NoError(t, first.Shutdown(), "the stop of the engine leaves pass 1 open, as a SIGTERM does")

	second := h.engineWith(t, shortOwnerWait)
	client := h.client(t, testVersion)

	assert.Equal(t, runRunning, stateOfRun(t, client, passID(testRoundBase, 1, 1)), "pass 1 spans the restart and is open on the new engine")
	assert.Equal(t, recorded, passRow(t, second, 1, 1), "the restart changes no row of pass 1")
	assert.Equal(t, spent, spendRows(t, second), "the restart writes no second row of spend and loses none")

	closed, err := client.CloseRound(t.Context(), testRoundBase)
	require.NoError(t, err)
	assert.Equal(t, 1, closed)
	assert.Equal(t, ledger.RoundClosed, roundStatusOf(t, second, 1))
	assert.Equal(t, ledger.PassState(runCancelled), passRow(t, second, 1, 1).State, "the close marks the open pass canceled")
	assert.Equal(t, recorded.Carried, passRow(t, second, 1, 1).Carried, "the close keeps the state that pass 1 read")

	_, err = second.RunFile(testRound, testProject, file, modeOff())
	require.NoError(t, err)

	next := passID(testRoundBase, 2, 1)
	require.True(t, waitUntil(func() bool {
		return slices.ContainsFunc(stepNamesOf(t, second, next), func(name string) bool { return strings.HasPrefix(name, roundPassKind) })
	}), "pass 1 of round 2 reads its pass on the engine that spanned the restart")

	number, err := client.OpenRound(t.Context(), testRoundBase)
	require.NoError(t, err)
	assert.Equal(t, 2, number, "round 2 opens a new record")
	assert.Equal(t, next, passRow(t, second, 2, 1).Run)
	assert.Equal(t, ledger.Carried{Seen: 1, Posted: []string{"ran"}}, passRow(t, second, 2, 1).Carried, "round 2 starts from no state: it does not take the state of the closed round")
	assert.Equal(t, recorded.Carried, passRow(t, second, 1, 1).Carried, "round 1 keeps its record")
	assert.Equal(t, spent, spendRows(t, second), "round 2 neither counts the spend of round 1 again nor drops it")
}

func TestRoundContinue_ARefusedSyncHoldsTheRoundInTheRecordAndTheNextRunOfTheRoundItemResumesFromIt(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	forge := &refusingRounds{}
	h.rounds = forge
	engine := h.engine(t)
	client := h.client(t, testVersion)
	file := writeFlow(t, refusedSyncFlow)

	_, err := engine.RunFile(testRound, testProject, file, modeOff())
	require.NoError(t, err)
	// A failed pass 1 ends the wait at once, so the message names the failure and the test does not wait out the timeout.
	settled := waitUntil(func() bool {
		first := stateOfRun(t, client, passID(testRoundBase, 1, 1))

		return first == runFailed || first == runDone && stateOfRun(t, client, passID(testRoundBase, 1, 2)) == runDone
	})
	require.True(t, settled && stateOfRun(t, client, passID(testRoundBase, 1, 1)) == runDone, "pass 1 and pass 2 ended; the runs of the passes:\n%s", passDump(t, engine))

	assert.Equal(t, runDone, stateOfRun(t, client, passID(testRoundBase, 1, 1)), "pass 1 ended after its refused sync")
	assert.Equal(t, RunState("absent"), stateOfRun(t, client, passID(testRoundBase, 1, 3)), "the hold of the record stops the round: pass 2 starts no pass")
	assert.Equal(t, ledger.Carried{Held: roundsync.ReasonRefused, Seen: 1, Posted: []string{""}}, passRow(t, engine, 1, 2).Carried, "the record holds the refusal")
	assert.Len(t, forge.requests(), 1, "the pass that read the hold asked the forge for nothing")

	open, err := client.OpenRound(t.Context(), testRoundBase)
	require.NoError(t, err, "round continue takes a base whose round is open")
	assert.Equal(t, 1, open)

	_, err = engine.RunFile(testRound, testProject, file, modeOff(), RunOnOpen(workflow.OnOpenJoin))
	require.NoError(t, err, "round continue runs the round item again")
	require.True(t, waitUntil(func() bool { return stateOfRun(t, client, passID(testRoundBase, 1, 3)) == runDone }), "pass 3 ended; the runs of the passes:\n%s", passDump(t, engine))

	assert.Equal(t, ledger.Carried{Seen: 2, Posted: []string{"", roundsync.ReasonRefused}}, passRow(t, engine, 1, 3).Carried, "the run read the hold from the record and cleared it")
	assert.Equal(t, []roundsync.Request{{Base: "integration", Trunk: "main"}, {Base: "integration", Trunk: "main"}}, forge.requests(), "the pass after the continue syncs the trunk again")
	assert.Equal(t, RunState("absent"), stateOfRun(t, client, passID(testRoundBase, 1, 4)), "the trunk is current, so the round asks for no pass")

	number, err := client.OpenRound(t.Context(), testRoundBase)
	require.NoError(t, err)
	assert.Equal(t, 1, number, "the continue opens no new round")
}
