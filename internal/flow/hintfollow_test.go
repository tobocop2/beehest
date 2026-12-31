package flow

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// namedCommands gives the commands that an error names, each as its words and its id, in the order of the text.
func namedCommands(err error) []string {
	named := []string{}
	for _, call := range namedCommand.FindAllStringSubmatch(err.Error(), -1) {
		named = append(named, call[1]+" "+call[2])
	}

	return named
}

// passError is the error of the failed run of the pass with this id.
func passError(t *testing.T, client *Client, id string) error {
	t.Helper()

	pollRunState(t, client, id, runFailed)
	row, err := runRowOf(client.store(), id)
	require.NoError(t, err)

	return row.Error
}

const hintAgentRoundFlow = `def main(item):
    if round_pass().number == 0:
        next_pass()
        return None
    agent(model = "m", prompt = "prompts/a.md", name = "a", edits = False)
`

func TestHints_APassThatCannotReadItsCommitNamesCommandsThatWork(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	h.agents.err = &worktree.MissingCommitError{Item: testRound, At: "c0ffee", Err: errFake}
	engine := h.engine(t)
	client := h.client(t, testVersion)
	pass := passID(testRoundBase, 1, 1)

	_, err := engine.RunFile(testRound, testProject, flowFile(t, hintAgentRoundFlow, "x"), modeOff())
	require.NoError(t, err)

	failed := passError(t, client, pass)
	require.ErrorContains(t, failed, "does not hold the commit c0ffee")
	require.Equal(t, []string{"cancel --run " + pass, "run " + testRound}, namedCommands(failed), "%v", failed)

	require.NoError(t, client.CancelRun(pass), "the first command of the hint works")
	require.NoError(t, hintRun(t, hintState{engine: engine}, testRound), "the second command of the hint works")
}

const hintTwoCommandRoundFlow = `def main(item):
    if round_pass().number == 0:
        next_pass()
        return None
    command(name = "one", run = ["probe"])
    command(name = "two", run = ["probe"])
`

func TestHints_APassThatLosesItsClaimNamesCommandsThatWork(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	clk := &leaseClock{now: time.Unix(1_000_000, 0)}
	engine := launchedWith(t, h, func(deps *Deps) {
		clk.install(&deps.Clock)
		deps.Clock.After = (&timerSet{}).after
	})
	h.commands.reply = func(CommandRequest) (CommandOutput, error) {
		clk.advance(trustLimit)
		engine.beatClaims()

		return CommandOutput{}, nil
	}
	client := h.client(t, testVersion)
	pass := passID(testRoundBase, 1, 1)

	_, err := engine.RunFile(testRound, testProject, writeFlow(t, hintTwoCommandRoundFlow), modeOff())
	require.NoError(t, err)

	failed := passError(t, client, pass)
	require.ErrorContains(t, failed, errClaimLost.Error())
	require.Equal(t, []string{"cancel --run " + pass, "run " + testRound}, namedCommands(failed), "%v", failed)

	require.NoError(t, client.CancelRun(pass), "the first command of the hint works")
	require.NoError(t, hintRun(t, hintState{engine: engine}, testRound), "the second command of the hint works")
}

func TestHints_TheErrorOfAFailedPhaseNamesOneWayOnForTheRunItEnds(t *testing.T) {
	t.Parallel()

	const (
		refused     = "the run does not start. "
		advice      = "Set agents.max_budget_usd to 0. If the agent() call sets max_budget_usd, also remove it. "
		ofItem      = "the agent step of item 12 ended as not-started (exit 0): "
		ofPass      = "the agent step of item round/integration/s1 ended as not-started (exit 0): "
		endTheRound = "Run beehest cancel --run round-integration/s1-r1-p1 to end it, then run beehest run round/integration/s1 to start again from the first step"
	)

	item := PhaseInput{Run: testRun, Item: testItem}
	pass := PhaseInput{Run: passID(testRoundBase, 1, 1), Item: testRound}

	for name, tc := range map[string]struct {
		in         PhaseInput
		note, want string
	}{
		"a refused cap":               {item, refused + agent.StepCapAdvice, ofItem + refused + advice + "Then run beehest resume 12 --on-this-file. The finished steps stay. But an agent call whose line or column moved runs again and costs again"},
		"a refused cap of a pass":     {pass, refused + agent.StepCapAdvice, ofPass + refused + advice + endTheRound},
		"any other failure":           {item, "no login", ofItem + "no login. Fix the cause, then run beehest resume 12"},
		"any other failure of a pass": {pass, "no login", ofPass + "no login. Fix the cause. " + endTheRound},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := phaseEnd(tc.in, PhaseOutput{Outcome: agent.OutcomeNotStarted, Note: tc.note}, time.Time{})

			require.EqualError(t, err, tc.want)
		})
	}
}

func TestHints_AForkWhoseCommitTheCloneLacksNamesCommandsThatWorkForTheLastRun(t *testing.T) {
	t.Parallel()

	missing := fmt.Errorf("the clone lacks it: %w", worktree.ErrNoForkCommit)

	t.Run("the refusal of the fork", func(t *testing.T) {
		t.Parallel()

		_, _, client, placer := editedRun(t)
		placer.err = missing

		_, err := client.Fork(ForkRequest{Run: testRun, Step: "command:show#1"})

		require.ErrorIs(t, err, errBadFork)
		require.Equal(t, []string{"run " + testItem}, namedCommands(err), "%v", err)
	})

	t.Run("a finished run", func(t *testing.T) {
		t.Parallel()

		s, _ := hintItem(t, bodyFlow("pass"), 0)

		err := s.client.startAgain(testItem, missing)

		require.Equal(t, []string{"run " + testItem}, namedCommands(err), "%v", err)
		require.NoError(t, hintRun(t, s, testItem), "the command of the hint works")
	})

	t.Run("a failed run", func(t *testing.T) {
		t.Parallel()

		s, h := hintItem(t, bodyFlow(`fail("boom")`), 0)

		err := s.client.startAgain(testItem, missing)

		require.Equal(t, []string{"cancel " + testItem, "run " + testItem}, namedCommands(err), "%v", err)
		require.NoError(t, s.client.Cancel(testItem), "the first command of the hint works")
		h.tick(t)
		require.NoError(t, hintRun(t, s, testItem), "the second command of the hint works")
	})
}

func TestHints_AMoveOfAFailedRunThatEndedNamesCommandsThatWork(t *testing.T) {
	t.Parallel()

	_, h := hintItem(t, bodyFlow(`fail("boom")`), 0)
	client := h.client(t, otherBuild)

	err := client.moveNamed(t.Context(), attemptPlan{Join: testRun, Move: true}, testItem, "")

	require.ErrorContains(t, err, "ended before it could move")
	require.ErrorContains(t, err, "beehest resume "+testItem+" --on-this-build")
	require.Equal(t, []string{"resume " + testItem}, namedCommands(err), "%v", err)
	require.NoError(t, client.ResumeOnThisBuild(testItem), "the command of the hint works")

	t.Run("a run that ended well", func(t *testing.T) {
		t.Parallel()

		s, h := hintItem(t, "def main(item):\n    pass\n", 0)
		client := h.client(t, otherBuild)

		err := client.moveNamed(t.Context(), attemptPlan{Join: testRun, Move: true}, testItem, "")

		require.ErrorIs(t, err, ErrWrongState)
		require.EqualError(t, err, ErrWrongState.Error()+": "+testRun+" ended before it could move to this build. Run beehest run "+testItem+" "+testProject+" to start again")
		require.Equal(t, []string{"run " + testItem}, namedCommands(err), "%v", err)

		require.NoError(t, s.engine.Shutdown(t.Context()))

		h.opts.Version = otherBuild
		require.NoError(t, hintRun(t, hintState{engine: h.engine(t)}, testItem), "the command of the hint works")
		assert.Equal(t, runDone, stateOfRun(t, client, runID(testItem, 2)))
	})

	t.Run("a failed pass of a round", func(t *testing.T) {
		t.Parallel()

		h := roundOfNoRepository(t)
		engine := h.engine(t)
		_, err := engine.RunFile(testRound, testProject, writeFlow(t, hintSecondRoundFails), modeOff())
		require.NoError(t, err)

		client := h.client(t, otherBuild)
		pass := passID(testRoundBase, 1, 1)
		pollRunState(t, client, pass, runFailed)

		err = client.moveNamed(t.Context(), attemptPlan{Join: runID(testRound, 1), Move: true}, testRound, "")

		require.ErrorIs(t, err, ErrWrongState)
		require.EqualError(t, err, ErrWrongState.Error()+": "+pass+" ended before it could move to this build. Run beehest cancel --run "+pass+
			" to end it, then run beehest run "+testRound+" "+testProject+" to start again from the first step")
		require.Equal(t, []string{"cancel --run " + pass, "run " + testRound}, namedCommands(err), "%v", err)

		require.NoError(t, client.CancelRun(pass), "the first command of the hint works")
		require.NoError(t, engine.Shutdown(t.Context()))

		h.opts.Version = otherBuild
		require.NoError(t, hintRun(t, hintState{engine: h.engine(t)}, testRound), "the second command of the hint works")
		assert.Equal(t, runDone, stateOfRun(t, client, runID(testRound, 2)))
	})
}

func TestHints_AMoveOfACanceledRunThatEndedNamesCommandsThatWork(t *testing.T) {
	t.Parallel()

	for _, use := range []string{"resume", "run"} {
		t.Run(use, func(t *testing.T) {
			t.Parallel()

			s, h := hintItem(t, bodyFlow(`fail("boom")`), 0)
			require.NoError(t, s.client.Cancel(testItem))
			h.tick(t)

			client := h.client(t, otherBuild)
			err := client.moveNamed(t.Context(), attemptPlan{Join: testRun, Move: true}, testItem, "")

			require.ErrorContains(t, err, "beehest resume "+testItem+" --on-this-build")
			require.Equal(t, []string{"resume " + testItem, "run " + testItem}, namedCommands(err), "%v", err)

			if use == "resume" {
				require.NoError(t, client.ResumeOnThisBuild(testItem), "the first command works from the build that prints it")

				return
			}

			require.NoError(t, s.engine.Shutdown(t.Context()))

			h.opts.Version = otherBuild
			require.NoError(t, hintRun(t, hintState{engine: h.engine(t)}, testItem), "the second command works from the build that prints it")
			assert.Equal(t, runDone, stateOfRun(t, client, runID(testItem, 2)))
		})
	}
}

func TestHints_AnOpenRunThatCannotMoveIsEndedOnItsBuildBeforeTheStartOnThisOne(t *testing.T) {
	t.Parallel()

	for name, stored := range map[string]string{
		"another step list":    testVersion + "+other",
		"a list that is wrong": testVersion + "+gate1.gate2.gate3",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, engine, other := strandedHarness(t)
			setVersion(t, h, stored)
			expireLease(h)

			err := other.ResumeOnThisBuild(testItem)
			require.ErrorIs(t, err, errStranded)
			require.ErrorContains(t, err, "Finish the run on the build that started it, or end it there with beehest cancel "+testItem+" and start the item again on this one")
			require.Equal(t, []string{"cancel " + testItem, "run " + testItem}, namedCommands(err), "%v", err)

			require.NoError(t, engine.Shutdown(t.Context()))

			h.opts.Version = otherBuild
			file := writeFlow(t, "def main(item):\n    pass\n")
			here := h.engine(t)

			_, err = here.RunFile(testItem, testProject, file, modeOff())
			require.ErrorIs(t, err, errStranded, "a start beside the open run is refused, so the cancel comes first")

			there := h.client(t, testVersion)
			there.version = stored
			require.NoError(t, there.Cancel(testItem), "the first command works on the build that started the run")

			_, err = here.RunFile(testItem, testProject, file, modeOff())
			require.NoError(t, err, "the second command works on this build")
			assert.Equal(t, runDone, stateOfRun(t, other, runID(testItem, 2)))
		})
	}
}

func TestHints_TheAdviceOfAShippedWorkflowWorksAfterGatesWithNoVerdict(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	folder := filepath.Join(t.TempDir(), "shipped")
	require.NoError(t, os.CopyFS(folder, os.DirFS(filepath.Join("..", "cli", "initfiles"))))

	rig.h.facts = func(string) model.Project { return model.Project{Name: testProject, BaseBranch: "main"} }
	rig.h.writer = newFakeWriter()
	rig.h.agents.result = func(AgentRequest) agent.Result { return costing(1) }

	none := voidGate("the host gave nothing")
	rig.h.gate.results = []GateResult{{Passed: true, Head: rig.head}, none, none, none}

	engine := rig.h.engine(t)
	client := rig.h.client(t, testVersion)

	_, err := engine.RunFile(testItem, testProject, filepath.Join(folder, "workflow.star"), modeOff())

	require.ErrorContains(t, err, "the gate gave no verdict 3 times in a row")
	require.Equal(t, []string{"cancel " + testItem, "run " + testItem}, namedCommands(err), "%v", err)

	require.NoError(t, client.Cancel(testItem), "the first command of the hint works")
	rig.h.tick(t)
	require.NoError(t, hintRun(t, hintState{engine: engine}, testItem), "the second command of the hint works")

	assert.Equal(t, runDone, stateOfRun(t, client, runID(testItem, 2)))
}
