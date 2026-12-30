package flow

import (
	"context"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/agent"
)

const wantsOK = `output_check = lambda a: "" if a.verdict == "ok" else "the verdict " + a.verdict + " is not ok", `

func TestOutputCheck_AReasonRefusesTheFileAndTheNextTryCorrectsIt(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)

	var shown lockedBuffer

	rig.h.opts.Progress = &shown
	record := rig.answers([]string{`{"verdict":"no"}`, goodVerdict}, costing(1))

	_, err := rig.run(t, showVerdict(verdictTwice+wantsOK), againPrompt)
	require.NoError(t, err)
	assert.Equal(t, []string{"show ok"}, rig.h.commands.ran())

	seen := record.all()
	require.Len(t, seen, 2)

	lost := seen[1].request.Lost
	require.NotNil(t, lost)
	assert.Equal(t, "sess-1", lost.Session)
	assert.Contains(t, lost.Continue, "the verdict no is not ok")
	assert.JSONEq(t, `{"verdict":"no"}`, seen[1].file, "the refused file is there to correct")

	lines := refusalLines(shown.String())
	require.Len(t, lines, 1)
	assert.Contains(t, lines[0], "try 1: beehest refused the output file: the verdict no is not ok")
}

func TestOutputCheck_WithNoTryLeftTheRunFailsWithTheReason(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.answers([]string{`{"verdict":"no"}`}, exited)

	_, err := rig.run(t, showVerdict(`outputs = ["verdict"], `+wantsOK), againPrompt)

	require.ErrorContains(t, err, "the verdict no is not ok")
	assert.Empty(t, rig.h.commands.ran())
}

func TestOutputCheck_ACheckMayBuildAStruct(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.answers([]string{goodVerdict}, exited)

	_, err := rig.run(t, showVerdict(`outputs = ["verdict"], output_check = lambda a: struct(reason = "").reason, `), againPrompt)

	require.NoError(t, err)
}

func TestOutputCheck_ACheckThatCannotJudgeFailsTheStepWithNoOtherTry(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ check, message string }{
		"a step builtin":  {`lambda a: command(run = ["x"])`, "an output_check reads the outputs only and cannot call command"},
		"an error":        {`lambda a: fail("the check broke")`, "the check broke"},
		"no text":         {`lambda a: None`, "the output_check returned a NoneType"},
		"a missing field": {`lambda a: a.absent`, "absent"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			record := rig.answers([]string{goodVerdict}, exited)

			_, err := rig.run(t, showVerdict(verdictTwice+"output_check = "+c.check+", "), againPrompt)

			require.ErrorContains(t, err, c.message)
			assert.Len(t, record.all(), 1)
			assert.Empty(t, rig.h.commands.ran())
		})
	}
}

func TestOutputCheck_ARunThatACapStoppedIsNotChecked(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	capped := exited
	capped.Outcome = agent.OutcomeTurnCap
	rig.answers([]string{""}, capped)

	_, err := rig.run(t, bodyFlow("a = "+agentCallText(`outputs = ["verdict"], output_check = lambda a: "refused", `)+`command(run = ["show", a.stop])`+"\n"), againPrompt)

	require.NoError(t, err)
	assert.Equal(t, []string{"show turns"}, rig.h.commands.ran())
}

func TestOutputCheck_NeedsOutputs(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	record := rig.answers([]string{goodVerdict}, exited)

	_, err := rig.run(t, bodyFlow("a = "+agentCallText(`output_check = lambda a: "", `)), againPrompt)

	require.ErrorContains(t, err, "output_check needs outputs")
	assert.Empty(t, record.all())
}

func TestOutputCheck_MustBeAFunction(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	record := rig.answers([]string{goodVerdict}, exited)

	_, err := rig.run(t, showVerdict(`outputs = ["verdict"], output_check = "verdict", `), againPrompt)

	require.ErrorContains(t, err, "output_check must be a function of one argument")
	assert.Empty(t, record.all())
}

func TestOutputCheck_AnEngineStoppedInTheCorrectionKeepsTheReason(t *testing.T) {
	t.Parallel()

	eachStore(t, func(t *testing.T, rig *agentRig) {
		t.Helper()

		record := rig.answers([]string{`{"verdict":"no"}`, "", goodVerdict}, costing(1))
		rig.h.agents.hangAt = 2

		ctx, stop := context.WithCancel(t.Context())
		defer stop()

		killed, err := NewEngine(ctx, rig.h.opts, rig.h.deps())
		require.NoError(t, err)
		require.NoError(t, killed.Launch())

		flow := flowFile(t, showVerdict(verdictTwice+wantsOK), againPrompt)

		go func() {
			_, _ = killed.RunFile(testItem, testProject, flow, modeOff()) //nolint:errcheck // the engine stops while the run is open
		}()

		waitOn(t, waiting[struct{}]{what: "the agent of the correction to run", read: func() (struct{}, bool, error) {
			return struct{}{}, len(rig.h.agents.seen()) == 2, nil
		}})
		stop()
		require.NoError(t, killed.Shutdown(t.Context()))

		last := rig.h.engine(t)
		handle, err := dbos.RetrieveWorkflow[ItemResult](last.ctx, testRun)
		require.NoError(t, err)

		_, err = resultOfHandle(t, last.ctx, handle)
		require.NoError(t, err)

		seen := record.all()
		require.Len(t, seen, 3)
		require.NotNil(t, seen[2].request.Lost)
		assert.Contains(t, seen[2].request.Lost.Continue, "the verdict no is not ok")
		assert.Equal(t, []string{"show ok"}, rig.h.commands.ran())
	})
}

// The rule of the keyword refuses these values first, so no call of a workflow reaches this refusal.
func TestOutputCheck_AValueThatIsNoFunctionIsRefusedAtTheReadToo(t *testing.T) {
	t.Parallel()

	args := agentArgs{}
	err := args.values(agentRaw{check: starlark.MakeInt(3)})

	require.ErrorContains(t, err, "output_check must be a function of one argument")
}

// The outputs of a step come from JSON, so no step reaches this error.
func TestOutputCheck_AnOutputThatHasNoStarlarkFormIsAnError(t *testing.T) {
	t.Parallel()

	_, err := (&script{}).reasonOf(nil, map[string]any{"verdict": make(chan int)})

	require.ErrorContains(t, err, `output "verdict"`)
}
