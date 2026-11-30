package flow

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// integrationReplies makes the integration tool answer with the lines in order, and the last line for every later call.
func integrationReplies(rig *roundRig, lines ...string) {
	previous := rig.h.commands.reply

	var calls atomic.Int64

	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == integrationProgram {
			n := min(int(calls.Add(1))-1, len(lines)-1)

			return CommandOutput{Stdout: lines[n] + "\n"}, nil
		}

		return previous(request)
	}
}

// outcomeOf runs the round over the engine that waits and returns its value, or the error of the run.
func outcomeOf(t *testing.T, rig *roundRig) (roundValue, error) {
	t.Helper()

	engine := waitOverEngine(t, rig)
	rig.last = engine

	in, err := pinnedInput(moduleChecker(t), testItem, testProject, rig.file, modeOff())
	require.NoError(t, err)

	in.Entry = "round"
	result, err := engine.run(in)

	var value roundValue

	if err == nil {
		require.Nil(t, result.Stopped)
		require.NoError(t, json.Unmarshal(result.Value, &value))
	}

	return value, err
}

func TestRound_AnEmptyIntegrationAnswerEndsTheStepAndTheRoundWaitsWithPullRequest0(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "")
	rig.setRound("wait_hours", json.Number("1"))
	integrationReplies(rig, "pr=0 state=EMPTY")

	value, err := outcomeOf(t, rig)

	require.NoError(t, err)
	assert.Equal(t, "waiting", value.State)
	assert.Zero(t, value.PR)
}

func TestRound_AnEmptyIntegrationAnswerAsksTheOwnerAndSaysThereIsNoIntegrationPullRequest(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "")
	rig.setRound("next_base", "round-v")
	integrationReplies(rig, "pr=0 state=EMPTY")

	_, err := rig.run(t)

	require.NoError(t, err)
	require.Len(t, rig.questions, 1)
	assert.Contains(t, strings.ToLower(rig.questions[0]), "no integration pull request")
	assert.Empty(t, commandsNamed(rig, cutProgram), "an empty round cuts no next round")
}

func TestRound_AnOpenIntegrationPullRequestMakesTheQuestionSayNothingOfAMissingOne(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "")
	integrationReplies(rig, "pr=9 state=OPEN")

	_, err := rig.run(t)

	require.NoError(t, err)
	require.NotEmpty(t, rig.questions)
	assert.NotContains(t, strings.ToLower(rig.questions[0]), "no integration pull request")
}

func TestRound_AnIntegrationAnswerWithNoNumberThatIsNotEmptyStillStopsTheRun(t *testing.T) {
	t.Parallel()

	for name, line := range map[string]string{"state_open": "pr=0 state=OPEN", "no_state": "pr=0"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newRoundRig(t, "")
			rig.setRound("wait_hours", json.Number("1"))
			integrationReplies(rig, line)

			_, err := outcomeOf(t, rig)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "gave no pull request number")
		})
	}
}

func TestRound_AContinueAfterAnEmptyAnswerAsksTheForgeAgainAndTheOpenedPullRequestEndsTheEmptyQuestion(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "")
	rig.answers = []string{"CONTINUE", "STOP"}
	integrationReplies(rig, "pr=0 state=EMPTY", "pr=9 state=OPEN")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Len(t, commandsNamed(rig, integrationProgram), 2)
	require.Len(t, rig.questions, 2)
	assert.Contains(t, strings.ToLower(rig.questions[0]), "no integration pull request")
	assert.NotContains(t, strings.ToLower(rig.questions[1]), "no integration pull request")
}

func TestRound_AContinueAfterAnEmptyAnswerCutsNoNextRoundWhenNextBaseIsSet(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "")
	rig.setRound("next_base", "round-v")
	rig.answers = []string{"CONTINUE", "STOP"}
	integrationReplies(rig, "pr=0 state=EMPTY")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Len(t, commandsNamed(rig, integrationProgram), 2, "the answer CONTINUE asks the forge again")
	assert.Empty(t, commandsNamed(rig, cutProgram), "an empty round never counts as merged, so the answer CONTINUE cuts no next round")
}
