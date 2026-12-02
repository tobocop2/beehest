package flow

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// waitingValue is what the entry round returns when it waits: the state, the base, the integration pull request, the reason that held the round and the text for the owner.
type waitingValue struct {
	State   string `json:"state"`
	Base    string `json:"base"`
	PR      int    `json:"pr"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

func TestExampleRound_ARoundRunsAsAChainOfPassesThatCallNextPass(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")

	chain := rig.runRoundItem(t)

	require.NoError(t, chain.err)
	require.GreaterOrEqual(t, len(chain.passes), 2, "the round item run asks for pass 1, and each pass that moved or waited for an item asks for the next")

	for at, pass := range chain.passes {
		assert.Equal(t, fmt.Sprintf("round-main-r1-p%d", at+1), pass.ID, "the passes of the chain have the numbers 1, 2, 3 in order")
		assert.Equal(t, runDone, pass.State, "the state of %s", pass.ID)

		steps := strings.Join(stepNamesOf(t, rig.last, pass.ID), " ")
		assert.Contains(t, steps, "round_pass:", "%s reads the record of the round", pass.ID)
		assert.Equal(t, at < len(chain.passes)-1, strings.Contains(steps, "next_pass:"), "only the last pass of the chain asks for no next pass: %s", pass.ID)
		assert.NotContains(t, steps, "wait:", "no pass of the round waits in the run: %s", pass.ID)
	}

	assert.Equal(t, []string{"1", "3"}, rig.kids.started())
	assert.Empty(t, rig.questions, "the round asks the owner nothing: a round with nothing to move ends its pass")
}

func TestExampleRound_ARefusedSyncEndsThePassWaitingAndNamesRoundContinue(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "")
	rig.entry = "round"
	withSync(t, rig, &syncScript{lines: []string{"state=refused reason=sync-refused"}})

	chain := rig.runRoundItem(t)

	require.NoError(t, chain.err)
	require.Len(t, chain.passes, 1)
	assert.Equal(t, runDone, chain.passes[0].State, "the pass that the refusal held ended")

	result, err := rig.lastResult(rig.last, chain)

	require.NoError(t, err)
	assert.Nil(t, result.Stopped, "a refusal is no failed step")

	var value waitingValue

	require.NoError(t, json.Unmarshal(result.Value, &value))
	assert.Equal(t, "waiting", value.State)
	assert.Equal(t, syncRoundBase, value.Base)
	assert.Equal(t, "sync-refused", value.Reason)
	assert.Contains(t, value.Message, "Then run beehest round continue "+syncRoundBase+" to check the trunk again.")
	assert.NotContains(t, value.Message, "CONTINUE", "no answer of the owner ends the pass: the owner runs the command")
	assert.Equal(t, []string{value.Message}, rig.questions, "the rig records the waiting message as the one thing the owner reads")
}
