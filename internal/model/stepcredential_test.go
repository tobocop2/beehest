package model_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestCheckStepCredential_RefusesTheRolesOfTheEngineAndATextThatIsNoName(t *testing.T) {
	t.Parallel()

	require.NoError(t, model.CheckStepCredential("notes"))
	require.ErrorContains(t, model.CheckStepCredential("writer"), "belongs to the engine")
	require.ErrorContains(t, model.CheckStepCredential("tracker"), "belongs to the engine")
	require.ErrorContains(t, model.CheckStepCredential(""), "is not the name of a credential")
	require.ErrorContains(t, model.CheckStepCredential("../notes"), "is not the name of a credential")
}

func TestCredentialVars_HoldsEachVariableThatTheCredentialSets(t *testing.T) {
	t.Parallel()

	for _, pair := range model.CredentialEnv("a-token", "/new/gh") {
		name, _, _ := strings.Cut(pair, "=")
		assert.Contains(t, model.CredentialVars(), name)
	}
}
