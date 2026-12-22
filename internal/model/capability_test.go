package model_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestMissingAbility_NamesTheAbilityAndTheReasonAndHasTheCause(t *testing.T) {
	t.Parallel()

	bare := &model.MissingAbility{Ability: "the commits"}
	require.ErrorIs(t, bare, model.ErrNoCapability)
	assert.Equal(t, "the forge cannot do this: the commits", bare.Error())

	full := &model.MissingAbility{Ability: "security alerts", Reason: "code scanning is off"}
	assert.Equal(t, "the forge cannot do this: security alerts: code scanning is off", full.Error())
}
