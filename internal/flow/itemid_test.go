package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/claim"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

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

	for _, id := range []string{"a b", "../x", "", "-x", "x/y"} {
		sentence := model.BadItemSentence(id)

		_, engineErr := engine.Run(id, testProject)
		require.ErrorIs(t, engineErr, ErrBadItem, id)
		require.ErrorContains(t, engineErr, sentence, id)

		_, claimErr := claim.ItemOf(id)
		require.Error(t, claimErr, id)
		assert.Contains(t, claimErr.Error(), sentence, id)

		sendErr := sendTarget(starlark.String(workflow.ItemTarget + id))
		require.Error(t, sendErr, id)
		assert.Contains(t, sendErr.Error(), sentence, id)
	}

	for _, id := range []string{"12", "fix-login", "round/main"} {
		_, claimErr := claim.ItemOf(id)
		require.NoError(t, claimErr, id)
		require.NoError(t, sendTarget(starlark.String(workflow.ItemTarget+id)), id)
		require.NoError(t, checkItemID(id), id)
	}
}
