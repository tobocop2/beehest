package flow

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/claim"
	"github.com/tobocop2/beehest/internal/workflow"
)

// refusedIDs are texts that are no item id.
var refusedIDs = []string{"a b", "../x", "", "-x", "x/y", "a-b c", "a-"}

// refusal is the sentence that every entry point gives for a text that is no item id.
func refusal(id string) string {
	return fmt.Sprintf(`%q: use an item id such as 12 or fix-login`, id)
}

func TestItemID_EveryEntryPointRefusesTheSameBadIds(t *testing.T) {
	t.Parallel()

	params, found := workflow.Signature("send")
	require.True(t, found)

	var sendTarget func(starlark.Value) error

	for _, param := range params {
		if param.Name == "to" {
			sendTarget = param.Rule
		}
	}

	require.NotNil(t, sendTarget)

	engine := newHarness(t).engine(t)

	for _, id := range refusedIDs {
		sentence := refusal(id)

		_, engineErr := engine.Run(id, testProject)
		require.ErrorIs(t, engineErr, ErrBadItem, id)
		require.ErrorContains(t, engineErr, sentence, id)

		_, claimErr := claim.ItemOf(id)
		require.Error(t, claimErr, id)
		assert.Contains(t, claimErr.Error(), sentence, id)

		sendErr := sendTarget(starlark.String(workflow.ItemTarget + id))
		require.Error(t, sendErr, id)
		assert.Contains(t, sendErr.Error(), sentence, id)
		assert.Contains(t, sendErr.Error(), workflow.SendTargetHint, id)
	}

	for _, id := range []string{"12", "fix-login", "round/main"} {
		_, claimErr := claim.ItemOf(id)
		require.NoError(t, claimErr, id)
		require.NoError(t, sendTarget(starlark.String(workflow.ItemTarget+id)), id)
		require.NoError(t, checkItemID(id), id)
	}
}

func TestItemID_EveryClientCallThatTakesAnItemRefusesABadIdWithTheSameSentence(t *testing.T) {
	t.Parallel()

	client := newHarness(t).client(t, testVersion)

	for _, id := range refusedIDs {
		_, lanesErr := client.Lanes(id)
		require.ErrorIs(t, lanesErr, ErrBadItem, id)
		require.ErrorContains(t, lanesErr, refusal(id), id)

		_, openErr := client.OpenRun(id)
		require.ErrorIs(t, openErr, ErrBadItem, id)
		require.ErrorContains(t, openErr, refusal(id), id)

		holdErr := client.HoldGate(id)
		require.ErrorIs(t, holdErr, ErrBadItem, id)
		require.ErrorContains(t, holdErr, refusal(id), id)

		releaseErr := client.ReleaseGate(id)
		require.ErrorIs(t, releaseErr, ErrBadItem, id)
		require.ErrorContains(t, releaseErr, refusal(id), id)
	}
}
