package flow

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	freeModel     = "myhost/local-coder"
	unpricedModel = "vendor/unpriced"
)

// modelsFlow is a flow with one agent step for each model, in order.
func modelsFlow(models ...string) string {
	var body strings.Builder

	for i, name := range models {
		fmt.Fprintf(&body, "agent(model = %q, prompt = \"prompts/a.md\", name = \"s%d\")\n", name, i)
	}

	return bodyFlow(body.String())
}

// ranWithNoCap runs one step of freeModel whose cost is unknown with no cap, with freeModel declared free, and returns the engine that holds the finished run.
func ranWithNoCap(t *testing.T) *Engine {
	t.Helper()

	rig := newAgentRig(t)
	rig.h.opts.FreeModels = map[string]bool{freeModel: true}
	rig.reply("", unpriced())
	engine := rig.h.engine(t)

	_, err := engine.RunFile(testItem, testProject, flowFile(t, modelsFlow(freeModel), "x"), RunSandbox(rig.sandbox))
	require.NoError(t, err)

	return engine
}

// setRows changes every spend row of the engine.
func setRows(t *testing.T, engine *Engine, statement string, args ...any) {
	t.Helper()

	_, err := engine.ledger.DB().ExecContext(t.Context(), statement, args...)
	require.NoError(t, err)
}

func TestFreeModel_AnUnknownCostOfAFreeModelLetsTheNextStepStartUnderEveryCap(t *testing.T) {
	t.Parallel()

	for name, set := range map[string]func(*Options){
		"run":  func(o *Options) { o.MaxRunBudget = 100 },
		"tree": func(o *Options) { o.MaxTreeBudget = 100 },
		"week": func(o *Options) { o.MaxWeekBudget = 100 },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			set(&rig.h.opts)
			rig.h.opts.FreeModels = map[string]bool{freeModel: true}
			rig.reply("", unpriced())

			_, err := rig.run(t, modelsFlow(freeModel, freeModel), "x")

			require.NoError(t, err)
			assert.Len(t, rig.h.agents.seen(), 2)
		})
	}
}

func TestFreeModel_OneUnpricedStepOfAnotherModelKeepsTheCostUnknown(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.h.opts.MaxRunBudget = 100
	rig.h.opts.FreeModels = map[string]bool{freeModel: true}
	rig.reply("", unpriced())

	_, err := rig.run(t, modelsFlow(freeModel, unpricedModel, freeModel), "x")

	require.ErrorContains(t, err, "the cost is unknown")
	require.ErrorContains(t, err, "If the model has no price, declare it with price() in runners.star and restart beehest")
	require.ErrorContains(t, err, "A price of 0 also covers earlier steps of that model")
	assert.Len(t, rig.h.agents.seen(), 2)
}

func TestFreeModel_OnlyAPhaseThatTheRunMadeBeforeTheExecutionStartedProvesItsModel(t *testing.T) {
	t.Parallel()

	engine := ranWithNoCap(t)
	engine.maxWeekBudget = 100

	phases := phaseRows(t, engine, testRun)
	require.Len(t, phases, 1)

	made := phases[0].CreatedAt

	setRows(t, engine, `UPDATE spend SET at = ?`, made.UnixMilli())

	_, err := engine.checkCaps("q", testRun, "")
	require.NoError(t, err, "a phase that the run made when the execution started proves its model")

	setRows(t, engine, `UPDATE spend SET at = ?`, made.UnixMilli()-1)

	_, err = engine.checkCaps("q", testRun, "")
	require.ErrorContains(t, err, "the cost is unknown", "a phase that the run made after the execution proves nothing")

	row := ledger.Unpriced{Run: testRun, Name: "agent:s0#1", At: made}
	phase := func(call, model string, at time.Time) startedPhase {
		return startedPhase{PhaseInput: PhaseInput{Call: call, Model: model}, made: at}
	}

	assert.False(t, engine.ranFree(nil, row), "a run with no phases proves nothing")
	assert.False(t, engine.ranFree([]startedPhase{phase("agent:s1#1", freeModel, made)}, row), "the phase of another call proves nothing")
	assert.False(t, engine.ranFree([]startedPhase{phase(row.Name, freeModel, made.Add(-time.Second)), phase(row.Name, unpricedModel, made)}, row), "the last phase before the execution names its model")
}

func TestFreeModel_ACallWithAnUnknownCostAndNoLedgerRowKeepsTheRunCostUnknown(t *testing.T) {
	t.Parallel()

	engine, _ := forkOfModels(t, unpricedModel, freeModel)
	engine.maxRunBudget = 100
	setRows(t, engine, `DELETE FROM spend WHERE call_name = 'agent:s0#1'`)

	_, err := engine.checkCaps("q", testRun, "")

	require.ErrorContains(t, err, "the cost is unknown")
}

func TestFreeModel_TheRerunMarkOfACallNameIsNotPartOfTheStepThatRendered(t *testing.T) {
	t.Parallel()

	engine := ranWithNoCap(t)
	engine.maxWeekBudget = 100
	setRows(t, engine, `UPDATE spend SET call_name = call_name || '/rerun'`)

	_, err := engine.checkCaps("q", testRun, "")

	require.NoError(t, err)

	engine.maxRunBudget = 100

	_, err = engine.checkCaps("q", testRun, "")

	require.NoError(t, err, "the run cap matches the calls of the records with the executions of the ledger")
}

func TestFreeModel_ARunWithNoRecordsKeepsItsCostUnknown(t *testing.T) {
	t.Parallel()

	engine := ranWithNoCap(t)
	engine.maxWeekBudget = 100
	setRows(t, engine, `UPDATE spend SET run_id = 'deleted'`)

	_, err := engine.checkCaps("q", testRun, "")

	require.ErrorContains(t, err, "the cost is unknown")
}

func TestFreeModel_AnUnknownCostWithNoLedgerRowStaysUnknown(t *testing.T) {
	t.Parallel()

	engine := ranWithNoCap(t)
	engine.maxRunBudget = 100
	setRows(t, engine, `DELETE FROM spend`)

	_, err := engine.checkCaps("q", testRun, "")

	require.ErrorContains(t, err, "the cost is unknown")
}

// atSecondStep is the request to fork a run of two agent steps from its second one.
func atSecondStep(run string) ForkRequest { return ForkRequest{Run: run, Step: "agent:s1#2"} }

// forked forks a run as the request says, waits until the new run ends, and returns its id.
func forked(t *testing.T, client *Client, request ForkRequest) string {
	t.Helper()

	id, err := client.Fork(request)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		rows, err := dbos.ListWorkflows(client.flow, dbos.WithFilterWorkflowIDs(id))

		return err == nil && len(rows) == 1 && rows[0].Status == dbos.WorkflowStatusSuccess
	}, forkSettle, 25*time.Millisecond)

	return id
}

// forkOfModels runs one step of each model with no cap, and returns the engine with freeModel declared free, and a client that forks the run.
// A fork runs steps again, so a test sets the run cap after the forks that the cap must not stop.
func forkOfModels(t *testing.T, models ...string) (*Engine, *Client) {
	t.Helper()

	rig := newAgentRig(t)
	rig.reply("", unpriced())
	engine := rig.h.engine(t)

	_, err := engine.RunFile(testItem, testProject, flowFile(t, modelsFlow(models...), "x"), RunSandbox(rig.sandbox))
	require.NoError(t, err)

	engine.freeModels = map[string]bool{freeModel: true}

	return engine, rig.h.client(t, testVersion)
}

func TestFreeModel_AForkWithAnUnpricedStepBeforeTheForkPointKeepsTheCostUnknown(t *testing.T) {
	t.Parallel()

	engine, client := forkOfModels(t, unpricedModel, freeModel)
	first := forked(t, client, atSecondStep(testRun))
	second := forked(t, client, atSecondStep(first))
	engine.maxRunBudget = 100

	for _, run := range []string{first, second} {
		_, err := engine.checkCaps("q", run, "")

		require.ErrorContains(t, err, "the cost is unknown", run)
	}
}

func TestFreeModel_AForkOfARunThatUsedOnlyFreeModelsStarts(t *testing.T) {
	t.Parallel()

	engine, client := forkOfModels(t, freeModel, freeModel)
	engine.maxRunBudget = 100
	first := forked(t, client, atSecondStep(testRun))

	for _, run := range []string{first, forked(t, client, atSecondStep(first))} {
		_, err := engine.checkCaps("q", run, "")

		require.NoError(t, err, run)
	}
}

func TestFreeModel_AForkThatRunsAnotherModelAfterAFreeOriginKeepsTheCostUnknown(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", unpriced())
	rig.h.facts = func(project string) model.Project {
		return model.Project{Name: project, Repo: "o/n", BaseBranch: "main", Vars: map[string]any{"model": freeModel}}
	}
	engine := rig.h.engine(t)
	body := fmt.Sprintf("agent(model = %q, prompt = \"prompts/a.md\", name = \"s0\")\n", freeModel) +
		"agent(model = facts().vars[\"model\"], prompt = \"prompts/a.md\", name = \"s1\")\n"

	_, err := engine.RunFile(testItem, testProject, flowFile(t, bodyFlow(body), "x"), RunSandbox(rig.sandbox))
	require.NoError(t, err)

	engine.freeModels = map[string]bool{freeModel: true}
	client := rig.h.client(t, testVersion)
	records, err := client.records(testRun)
	require.NoError(t, err)

	calls := namedCalls(client.registry.Names(), records)
	step := calls[slices.IndexFunc(calls, func(call namedCall) bool { return strings.HasPrefix(call.name, "agent:s1") })].name
	id := forked(t, client, ForkRequest{Run: testRun, Step: step, Vars: map[string]any{"model": unpricedModel}})

	seen := rig.h.agents.seen()
	require.Equal(t, unpricedModel, seen[len(seen)-1].Model)

	engine.maxRunBudget = 100
	_, err = engine.checkCaps("q", id, "")

	require.ErrorContains(t, err, "the cost is unknown")
}

func TestFreeModel_AForkWhoseOriginCannotBeProvenKeepsTheCostUnknown(t *testing.T) {
	t.Parallel()

	for name, lose := range map[string]func(*testing.T, *Engine){
		"records": func(t *testing.T, engine *Engine) {
			t.Helper()
			require.NoError(t, dbos.DeleteWorkflows(engine.ctx, []string{testRun}, dbos.WithDeleteChildren()))
		},
		"rows": func(t *testing.T, engine *Engine) {
			t.Helper()
			setRows(t, engine, `DELETE FROM spend WHERE run_id = ?`, testRun)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			engine, client := forkOfModels(t, freeModel, freeModel)
			run := forked(t, client, atSecondStep(testRun))
			engine.maxRunBudget = 100
			lose(t, engine)

			_, err := engine.checkCaps("q", run, "")

			require.ErrorContains(t, err, "the cost is unknown")
		})
	}
}

func TestFreeModel_ARunCapCheckThatCannotReadTheChainReturnsTheError(t *testing.T) {
	t.Parallel()

	engine, client := forkOfModels(t, freeModel, freeModel)
	run := forked(t, client, atSecondStep(testRun))

	// The run sum reads the records of the run and its start first, so the third read of the store is the one for the run itself.
	for _, at := range []int{2, 3, 4} {
		failing := &Engine{ctx: &failingRead{Context: engine.ctx, at: at}, ledger: engine.ledger, registry: engine.registry, maxRunBudget: 100}

		_, err := failing.checkCaps("q", run, "")

		require.ErrorContains(t, err, "the store failed", at)
	}

	require.NoError(t, engine.ledger.Close())

	_, err := engine.unpricedOfChain(run)

	require.ErrorContains(t, err, "sum the spend in the ledger")
}

func TestFreeModel_AnUnreadableCostStaysUnknown(t *testing.T) {
	t.Parallel()

	engine := ranWithNoCap(t)
	rows, err := engine.ledger.UnpricedOfRun(t.Context(), testRun)
	require.NoError(t, err)
	require.Len(t, rows, 1)

	settled, err := engine.settleFree(agent.Spend{Unknown: true}, rows)
	require.NoError(t, err)
	assert.False(t, settled.Unknown)

	settled, err = engine.settleFree(agent.Spend{Unknown: true, Unreadable: true}, rows)
	require.NoError(t, err)
	assert.True(t, settled.Unknown)
}

func TestFreeModel_ACheckThatCannotReadTheRecordsOfARowReturnsTheError(t *testing.T) {
	t.Parallel()

	engine := ranWithNoCap(t)
	// The week sum reads the ledger only, so the first read of the store is the one for the model of the row.
	failing := &Engine{ctx: &failingRead{Context: engine.ctx, at: 1}, ledger: engine.ledger, maxWeekBudget: 100}

	got, err := failing.checkCaps("q", testRun, "")

	require.ErrorContains(t, err, "the store failed")
	assert.Nil(t, got.Stop)
}

func TestFreeModel_ARunCapCheckWhoseLedgerReadFailsReturnsTheError(t *testing.T) {
	t.Parallel()

	engine := ranWithNoCap(t)
	engine.maxRunBudget = 100
	require.NoError(t, engine.ledger.Close())

	_, err := engine.checkCaps("q", testRun, "")

	require.ErrorContains(t, err, "sum the spend in the ledger")
}
