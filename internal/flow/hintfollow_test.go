package flow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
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
		endTheRound = "Run beehest cancel --run round-integration/s1-r1-p1 to end it, then run beehest run round/integration/s1"
	)

	item := PhaseInput{Run: testRun, Item: testItem}
	pass := PhaseInput{Run: passID(testRoundBase, 1, 1), Item: testRound}

	for name, tc := range map[string]struct {
		in         PhaseInput
		note, want string
	}{
		"a refused cap":               {item, refused + agent.StepCapAdvice, ofItem + refused + advice + "Then run beehest resume 12 --on-this-file. The finished steps stay"},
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
