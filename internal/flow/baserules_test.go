package flow

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errNoRule = errors.New("REFUSE: the base does not require a rule")

// ruledRounds is the round writer of a test whose base has the rules that err says.
type ruledRounds struct {
	fakeRounds
	asked *[]string
	err   *error
}

func (r ruledRounds) BaseRules(_ context.Context, project, base, again string) error {
	*r.asked = append(*r.asked, project+"|"+base+"|"+again)

	return *r.err
}

const ruledFlow = "def main(item):\n    if round_pass().number == 0:\n        command(name = \"first\", run = [\"start\"])\n        next_pass()\n"

func TestRoundPass_TheFirstPassRefusesABaseThatLacksARuleAndTheAdviceStartsTheRound(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	asked, refusal := []string{}, errNoRule
	h.rounds = ruledRounds{fakeRounds: fakeRounds{commands: h.commands}, asked: &asked, err: &refusal}
	engine := h.engine(t)

	err := runFlowText(t, engine, testRound, ruledFlow)

	require.ErrorContains(t, err, errNoRule.Error())
	assert.Empty(t, h.commands.ran(), "nothing of the round starts")

	refusal = nil

	require.NoError(t, engine.asClient().Resume(testRound))
	require.NoError(t, runFlowText(t, engine, testRound, ruledFlow))
	pollRunState(t, h.client(t, testVersion), passID(testRoundBase, 1, 1), runDone)

	want := testProject + "|integration/s1|run `beehest resume " + testRound + "` and then `beehest run " + testRound + " " + testProject + "`"
	assert.Equal(t, []string{want, want}, asked, "the refused start and the start after it, and no later pass")
}

func TestRoundPass_AnEngineWithNoRoundWriterAsksForNoRule(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := launchedWith(t, h, func(deps *Deps) { deps.Rounds = nil })

	require.NoError(t, runFlowText(t, engine, testRound, "def main(item):\n    round_pass()\n"))
}
