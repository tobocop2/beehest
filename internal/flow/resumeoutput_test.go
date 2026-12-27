package flow

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

const (
	goodVerdict = `{"verdict":"ok"}`
	noOutput    = "the agent wrote no output file"
)

// onBothStores runs test once on SQLite and once on Postgres.
func onBothStores(t *testing.T, test func(t *testing.T, rig *agentRig)) {
	t.Helper()

	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		test(t, newAgentRig(t))
	})
	t.Run("postgres", func(t *testing.T) {
		t.Parallel()

		rig := newAgentRig(t)
		rig.h.opts.Database = storetest.NewPostgres(t)
		rig.h.fresh(t)
		test(t, rig)
	})
}

// repliesInTurn makes the agent start number n write bodies[n-1] to its output file, and a later start write the last body. An empty body writes nothing.
func (r *agentRig) repliesInTurn(cost float64, bodies ...string) {
	var starts atomic.Int32

	r.h.agents.result = func(request AgentRequest) agent.Result {
		n := min(int(starts.Add(1)), len(bodies))
		if body := bodies[n-1]; body != "" {
			r.put(outputPath(request.Prompt), body)
		}

		return costing(cost)
	}
}

// failedOnce runs the flow until it fails and returns the engine and the client that resume it.
func (r *agentRig) failedOnce(t *testing.T, flow, want string) (*Engine, *Client) {
	t.Helper()

	engine := r.h.engine(t)

	return engine, r.failedOn(t, engine, flow, want)
}

// failedOn is failedOnce on an engine that the test made.
func (r *agentRig) failedOn(t *testing.T, engine *Engine, flow, want string) *Client {
	t.Helper()

	_, err := engine.RunFile(testItem, testProject, flowFile(t, flow, "Write to {{ .output_file }}\n"), modeOff())
	require.ErrorContains(t, err, want)

	return r.h.client(t, testVersion)
}

// spentOf is what the status of the test run shows as spent.
func spentOf(t *testing.T, client *Client) float64 {
	t.Helper()

	view, err := client.Steps(testRun)
	require.NoError(t, err)

	return view.Spent.Cost
}

func resumedFlow(tries string) string {
	return bodyFlow(`command(run = ["first"])` + "\n" + "a = " + agentCallText(`outputs = ["verdict"], `+tries) + `command(run = ["show", a.verdict])` + "\n")
}

func TestResume_AStepThatWroteNoOutputFileRunsTheAgentAgain(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, rig *agentRig) {
		t.Helper()
		rig.repliesInTurn(3, "", goodVerdict)
		engine, client := rig.failedOnce(t, resumedFlow(""), noOutput)

		_, err := resumeAndJoin(t, engine, client)

		require.NoError(t, err)
		assert.Len(t, rig.h.agents.seen(), 2)
		assert.Equal(t, []string{"first", "show ok"}, rig.h.commands.ran(), "the step before the agent ran once")
		assert.InDelta(t, 6, spentOf(t, client), 0, "the cost of the try that wrote nothing stays on record")
	})
}

func TestResume_AnOutputFileThatFailsItsCheckRunsTheAgentAgain(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ extra, body, want string }{
		"not json":        {"", "verdict: ok", "is not a JSON object"},
		"missing output":  {"", `{"other":"x"}`, `did not write the output "verdict"`},
		"not a string":    {"", `{"verdict":3}`, `"verdict" must be a string`},
		"a second output": {`sole_output = "verdict", `, `{"verdict":""}`, `did not write the output`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			rig.repliesInTurn(1, c.body, goodVerdict)
			flow := resumedFlow(c.extra)
			if c.extra != "" {
				flow = bodyFlow(`command(run = ["first"])` + "\n" + "a = " + agentCallText(`outputs = ["verdict", "other"], `+c.extra) + `command(run = ["show", a.verdict])` + "\n")
			}

			engine, client := rig.failedOnce(t, flow, c.want)

			_, err := resumeAndJoin(t, engine, client)

			require.NoError(t, err)
			assert.Len(t, rig.h.agents.seen(), 2)
		})
	}
}

func TestResume_ARefusedCommitMessageRunsTheAgentAgain(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)

	var starts atomic.Int32

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		body := "Body.\\n\\n" + signedOff
		if starts.Add(1) > 1 {
			body = "Body."
		}

		rig.put(filepath.Join(rig.dir, "a.txt"), "one")
		rig.put(outputPath(request.Prompt), `{"commit_subject":"fix(a): x","commit_body":"`+body+`"}`)

		return exited
	}
	engine, client := rig.failedOnce(t, commitFlow(""), "must not end with a trailer")

	_, err := resumeAndJoin(t, engine, client)

	require.NoError(t, err)
	assert.EqualValues(t, 2, starts.Load())
	assert.Equal(t, "fix(a): x\n\nBody.", gitIn(t, rig.dir, "log", "-1", "--format=%B"))
}

func TestResume_GivesOneTryEachTimeAfterTheOutputTries(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, rig *agentRig) {
		t.Helper()
		rig.repliesInTurn(1, "", "", "", "", goodVerdict)
		engine, client := rig.failedOnce(t, resumedFlow("output_tries = 2, "), noOutput)
		require.Len(t, rig.h.agents.seen(), 2, "the run makes its two tries")

		for _, want := range []int{3, 4} {
			_, err := resumeAndJoin(t, engine, client)

			require.ErrorContains(t, err, noOutput)
			require.Len(t, rig.h.agents.seen(), want, "a resume gives one try")
			assert.InDelta(t, float64(want), spentOf(t, client), 0)
		}

		_, err := resumeAndJoin(t, engine, client)

		require.NoError(t, err)
		assert.Len(t, rig.h.agents.seen(), 5)
		assert.Equal(t, []string{"first", "show ok"}, rig.h.commands.ran())
		assert.InDelta(t, 5, spentOf(t, client), 0)
	})
}

func TestResume_TheNewTryCountsAsTheSameCall(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.repliesInTurn(1, "", goodVerdict)
	flow := bodyFlow("a = " + agentCallText(`outputs = ["verdict"], `) + `command(run = ["show", a.verdict])` + "\n")
	engine, client := rig.failedOnce(t, flow, noOutput)

	_, err := resumeAndJoin(t, engine, client)

	require.NoError(t, err)

	calls, err := engine.ledger.CountCalls(t.Context(), testItem, "agent:a#", nil)
	require.NoError(t, err)
	assert.Equal(t, 1, calls)
}

func TestResume_ARunAtItsCapStopsAgainAndDoesNotStartTheAgent(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, rig *agentRig) {
		t.Helper()
		rig.h.opts.MaxRunBudget = 5
		rig.repliesInTurn(3, "")
		engine, client := rig.failedOnce(t, resumedFlow(""), noOutput)

		_, err := resumeAndJoin(t, engine, client)
		require.ErrorContains(t, err, noOutput, "3 spent is under the cap, so the try runs")
		require.Len(t, rig.h.agents.seen(), 2)

		require.NoError(t, client.Resume(testItem))
		waitOn(t, waiting[struct{}]{what: "the resumed run to stop on the cap", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) {
			return struct{}{}, stoppedRun(t, client, testRun) != nil, nil
		}})

		assert.InDelta(t, 6, stoppedRun(t, client, testRun).Spent, 0, "both tries count against the cap")
		assert.Len(t, rig.h.agents.seen(), 2, "no agent starts past the cap")
	})
}

func TestResume_AnEngineKilledInTheTryOfAResumeFinishesItOnce(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, rig *agentRig) {
		t.Helper()
		rig.repliesInTurn(1, "", goodVerdict)
		rig.h.agents.hangAt = 2
		first := rig.h.engine(t)
		_, err := first.RunFile(testItem, testProject, flowFile(t, resumedFlow(""), "Write to {{ .output_file }}\n"), modeOff())
		require.ErrorContains(t, err, noOutput)
		require.NoError(t, first.Shutdown(t.Context()))

		client := rig.h.client(t, testVersion)
		require.NoError(t, client.Resume(testItem))

		ctx, stop := context.WithCancel(t.Context())
		defer stop()

		killed, err := NewEngine(ctx, rig.h.opts, rig.h.deps())
		require.NoError(t, err)
		require.NoError(t, killed.Launch())
		waitOn(t, waiting[struct{}]{what: "the agent of the resumed try to run", read: func() (struct{}, bool, error) {
			return struct{}{}, len(rig.h.agents.seen()) == 2, nil
		}})
		stop()
		require.NoError(t, killed.Shutdown(t.Context()))

		last := rig.h.engine(t)
		handle, err := dbos.RetrieveWorkflow[ItemResult](last.ctx, testRun)
		require.NoError(t, err)

		_, err = resultOfHandle(t, handle)

		require.NoError(t, err)
		assert.Equal(t, 1, rig.h.agents.maxTotal, "no two agents of the step run at the same time")
		assert.Equal(t, []string{"first", "show ok"}, rig.h.commands.ran())
	})
}

func TestResume_TwoItemsThatFailedAtTheSameTimeBothRunTheirAgentAgain(t *testing.T) {
	t.Parallel()

	const flow = "def worker(item):\n    a = " + `agent(model = "m", prompt = "prompts/a.md", outputs = ["verdict"], name = "a")` + "\n\n" +
		"def main(item):\n    done = gather(spawn(items = [\"21\", \"22\"], entry = \"worker\"))\n" +
		"    bad = [r.item for r in done.results if not r.ok]\n    if bad:\n        fail(\"failed: \" + \" \".join(bad))\n"

	onBothStores(t, func(t *testing.T, rig *agentRig) {
		t.Helper()
		rig.repliesInTurn(1, "", "", goodVerdict)
		engine, client := rig.failedOnce(t, flow, "failed: 21 22")

		_, err := resumeAndJoin(t, engine, client)

		require.NoError(t, err)
		assert.Len(t, rig.h.agents.seen(), 4, "each item runs its agent once more")
	})
}

func TestResume_AnAcceptedStepReplaysFromItsRecord(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.repliesInTurn(1, goodVerdict)
	flow := bodyFlow("a = " + agentCallText(`outputs = ["verdict"], `) + `fail("stopped after " + a.verdict)` + "\n")
	engine, client := rig.failedOnce(t, flow, "stopped after ok")
	require.NoError(t, os.Remove(outputPath(rig.h.agents.seen()[0].Prompt)))

	_, err := resumeAndJoin(t, engine, client)

	require.ErrorContains(t, err, "stopped after ok")
	assert.Len(t, rig.h.agents.seen(), 1)
}

func TestResume_RefusedEditsStartNoNewTry(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.h.agents.result = func(AgentRequest) agent.Result {
		result := exited
		result.Denials = []agent.Denial{{Tool: "Edit", Target: filepath.Join(rig.dir, "a.txt"), Edit: true}}

		return result
	}
	engine, client := rig.failedOnce(t, resumedFlow(""), "`beehest resume` does not run the step again")
	before := agentStepsOf(t, engine)

	_, err := resumeAndJoin(t, engine, client)

	require.ErrorContains(t, err, "`beehest resume` does not run the step again")
	assert.Len(t, rig.h.agents.seen(), 1)

	assert.Equal(t, before, agentStepsOf(t, engine), "the resume runs no step of the agent call again")
}

// agentStepsOf returns the recorded steps of the agent calls of the test run.
func agentStepsOf(t *testing.T, engine *Engine) []dbos.StepInfo {
	t.Helper()

	steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun)
	require.NoError(t, err)

	return slices.DeleteFunc(steps, func(step dbos.StepInfo) bool { return !strings.HasPrefix(step.StepName, "agent:") })
}

func TestResume_AStepThatPassedAfterTheStartOfAFailedChildIsNotRunAgain(t *testing.T) {
	t.Parallel()

	for name, own := range map[string]agent.Result{"with its outputs": exited, "stopped by the turn cap": {Outcome: agent.OutcomeTurnCap}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			keepsOwnStep(t, own)
		})
	}
}

// keepsOwnStep resumes a run whose child failed after the run finished an agent step of its own that ended as own.
func keepsOwnStep(t *testing.T, own agent.Result) {
	t.Helper()

	const flow = "def worker(item):\n    agent(model = \"m\", prompt = \"prompts/a.md\", outputs = [\"verdict\"], name = \"child\")\n\n" +
		"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\")\n" +
		"    a = agent(model = \"m\", prompt = \"prompts/a.md\", outputs = [\"verdict\"], name = \"own\")\n" +
		"    if not gather(runs).results[0].ok:\n        fail(\"the child failed\")\n    command(run = [\"show\", a.stop])\n"

	rig := newAgentRig(t)

	var childStarts, ownStarts atomic.Int32

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		switch {
		case request.Item != testItem && childStarts.Add(1) == 1:
		case request.Item == testItem:
			ownStarts.Add(1)

			if own.Outcome == exited.Outcome {
				rig.put(outputPath(request.Prompt), goodVerdict)
			}

			return own
		default:
			rig.put(outputPath(request.Prompt), goodVerdict)
		}

		return exited
	}
	engine, client := rig.failedOnce(t, flow, "the child failed")

	_, err := resumeAndJoin(t, engine, client)

	require.NoError(t, err)
	assert.EqualValues(t, 1, ownStarts.Load(), "the finished step of the parent keeps its result")
	assert.EqualValues(t, 2, childStarts.Load())
	assert.Len(t, rig.h.commands.ran(), 1)
}

func TestResume_AReadOnlyStepKeepsTheViolationOfTheTryThatWroteNothing(t *testing.T) {
	t.Parallel()

	rig, file := trackedRig(t)

	var starts atomic.Int32

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		if starts.Add(1) == 1 {
			rig.put(file, "changed by try one")

			return exited
		}

		rig.put(outputPath(request.Prompt), goodVerdict)

		return exited
	}
	flow := bodyFlow("a = " + agentCallText(`edits = False, outputs = ["verdict"], `) + `command(run = ["show", a.violations])` + "\n")
	engine, client := rig.failedOnce(t, flow, noOutput)

	_, err := resumeAndJoin(t, engine, client)

	require.NoError(t, err)
	require.Len(t, rig.h.commands.ran(), 1)
	assert.Contains(t, rig.h.commands.ran()[0], "changed the item folder", "the new try compares with the start of the call")
}
