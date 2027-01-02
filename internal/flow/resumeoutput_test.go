package flow

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

const goodVerdict = `{"verdict":"ok"}`

// repliesInTurn makes the agent start number n write bodies[n-1] to its output file, and a later start write the last body. An empty body writes nothing.
func (r *agentRig) repliesInTurn(bodies ...string) {
	var starts atomic.Int32

	r.h.agents.result = func(request AgentRequest) agent.Result {
		n := min(int(starts.Add(1)), len(bodies))
		if body := bodies[n-1]; body != "" {
			r.put(outputPath(request.Prompt), body)
		}

		return costing(1)
	}
}

// failedOnce runs the flow until it fails and returns the engine and the client that resume it.
func (r *agentRig) failedOnce(t *testing.T, flow, prompt, want string) (*Engine, *Client) {
	t.Helper()

	engine := r.h.engine(t)
	_, err := engine.RunFile(testItem, testProject, flowFile(t, flow, prompt), modeOff())
	require.ErrorContains(t, err, want)

	return engine, r.h.client(t, testVersion)
}

// resumedFlow is a command, an agent call with a declared output, and a command that shows the output.
func resumedFlow(more string) string {
	return bodyFlow(`command(run = ["first"])` + "\n" + "a = " + agentCallText(more) + `command(run = ["show", a.verdict])` + "\n")
}

func TestResumeOutput_AnOutputFileThatFailsItsCheckRunsTheAgentAgain(t *testing.T) {
	t.Parallel()

	const one = `outputs = ["verdict"], `

	for name, c := range map[string]struct{ more, body, want string }{
		"not json":        {one, "verdict: ok", "is not a JSON object"},
		"missing output":  {one, `{"other":"x"}`, `did not write the output "verdict"`},
		"not a string":    {one, `{"verdict":3}`, `"verdict" must be a string`},
		"a second output": {`outputs = ["verdict", "other"], sole_output = "verdict", `, `{"verdict":""}`, `did not write the output`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			rig.repliesInTurn(c.body, goodVerdict)
			engine, client := rig.failedOnce(t, resumedFlow(c.more), againPrompt, c.want)

			_, err := resumeAndJoin(t, engine, client)

			require.NoError(t, err)
			assert.Len(t, rig.h.agents.seen(), 2)
			assert.Equal(t, []string{"first", "show ok"}, rig.h.commands.ran(), "the step before the agent ran once")
		})
	}
}

func TestResumeOutput_TheNewTryAfterARefusedCommitMessageMakesTheCommit(t *testing.T) {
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
	engine, client := rig.failedOnce(t, commitFlow(""), againPrompt, "must not end with a trailer")

	_, err := resumeAndJoin(t, engine, client)

	require.NoError(t, err)
	assert.EqualValues(t, 2, starts.Load())
	assert.Equal(t, "fix(a): x\n\nBody.", gitIn(t, rig.dir, "log", "-1", "--format=%B"))
}

func TestResumeOutput_TheNewTryCountsAsTheSameCall(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.repliesInTurn("", goodVerdict)
	engine, client := rig.failedOnce(t, resumedFlow(`outputs = ["verdict"], `), againPrompt, noFile)

	_, err := resumeAndJoin(t, engine, client)
	require.NoError(t, err)

	calls, err := engine.ledger.CountCalls(t.Context(), testItem, "agent:a#", nil)
	require.NoError(t, err)
	assert.Equal(t, 1, calls)
}

func TestResumeOutput_AnEngineKilledInTheNewTryFinishesItOnce(t *testing.T) {
	t.Parallel()

	eachStore(t, func(t *testing.T, rig *agentRig) {
		t.Helper()
		rig.repliesInTurn("", goodVerdict)
		rig.h.agents.hangAt = 2
		first, client := rig.failedOnce(t, resumedFlow(`outputs = ["verdict"], `), againPrompt, noFile)
		require.NoError(t, first.Shutdown(t.Context()))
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

		_, err = resultOfHandle(t, last.ctx, handle)

		require.NoError(t, err)
		assert.Equal(t, 1, rig.h.agents.maxTotal, "no two agents of the step run at the same time")
		assert.Equal(t, []string{"first", "show ok"}, rig.h.commands.ran())
	})
}

func TestResumeOutput_TwoItemsThatFailedAtTheSameTimeBothRunTheirAgentAgain(t *testing.T) {
	t.Parallel()

	const flow = "def worker(item):\n    a = " + `agent(model = "m", prompt = "prompts/a.md", outputs = ["verdict"], name = "a")` + "\n\n" +
		"def main(item):\n    done = gather(spawn(items = [\"21\", \"22\"], entry = \"worker\"), failure = \"return\")\n" +
		"    bad = [r.item for r in done.results if not r.ok]\n    if bad:\n        fail(\"failed: \" + \" \".join(bad))\n"

	eachStore(t, func(t *testing.T, rig *agentRig) {
		t.Helper()
		rig.repliesInTurn("", "", goodVerdict)
		engine, client := rig.failedOnce(t, flow, againPrompt, "failed: 21 22")

		_, err := resumeAndJoin(t, engine, client)

		require.NoError(t, err)
		assert.Len(t, rig.h.agents.seen(), 4, "each item runs its agent once more")
	})
}

func TestResumeOutput_AReadOnlyStepKeepsTheViolationOfTheTryThatWroteNothing(t *testing.T) {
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
	engine, client := rig.failedOnce(t, flow, againPrompt, noFile)

	_, err := resumeAndJoin(t, engine, client)

	require.NoError(t, err)
	require.Len(t, rig.h.commands.ran(), 1)
	assert.Contains(t, rig.h.commands.ran()[0], "changed the item folder", "the new try compares with the start of the call")
}

func TestResumeOutput_ACallWhoseInputChangedRunsAgain(t *testing.T) {
	t.Parallel()

	rig := newAgainRig(t, newAgentRig(t), nil)
	rig.childFails["21"] = 1
	engine, client := rig.failedOnce(t, againFlow(againHandled+againCall("a", `inputs = {"ok": str(ok)}, `)+againEnd), "Child ok: {{ .ok }}. "+againPrompt, againFails)
	rig.finished = map[string]string{}

	_, err := resumeAndJoin(t, engine, client)

	require.NoError(t, err)
	assert.Equal(t, againState{shown: "a 12-a-start2 file-of-12-a-start2", total: 2}, rig.state(), "the other prompt takes a run of its own")
	rig.holds(t, client)
}

func TestResumeOutput_EachFinishedCallKeepsTheHeadOfItsOwnCommit(t *testing.T) {
	t.Parallel()

	rig := newAgainRig(t, commitRig(t), nil)
	rig.childFails["21"] = 1

	var starts atomic.Int32

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		n := strconv.Itoa(int(starts.Add(1)))
		rig.put(filepath.Join(rig.dir, "f"+n+".txt"), n)
		rig.put(outputPath(request.Prompt), `{"commit_subject":"fix(a): `+n+`","commit_body":"Body."}`)

		return exited
	}
	call := func(name string) string {
		return name + ` = agent(model = "m", prompt = "prompts/a.md", name = "` + name + `")` + "\n"
	}
	flow := againFlow(againHandled + call("a") + call("b") + `command(run = ["heads", a.head_sha, str(a.committed), b.head_sha, str(b.committed)])` + "\n" + againEnd)
	engine, client := rig.failedOnce(t, flow, againPrompt, againFails)
	tip := rig.tip(t)

	_, err := resumeAndJoin(t, engine, client)
	require.NoError(t, err)

	var shown []string

	for _, line := range rig.h.commands.ran() {
		if strings.HasPrefix(line, "heads ") {
			shown = append(shown, line)
		}
	}

	require.Len(t, shown, 2, "the resume walks both calls")
	assert.Equal(t, shown[0], shown[1], "the head of the first call is not the head of the later one")

	heads := strings.Fields(shown[0])
	require.Len(t, heads, 5)
	assert.NotEqual(t, heads[1], heads[3], "each call has the head of its own commit")
	assert.Equal(t, tip, rig.tip(t), "the walk commits nothing")
	assert.EqualValues(t, 2, starts.Load())
}
