package forgejo

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgetest"
)

func TestForge_DeclaresItsAbilities(t *testing.T) {
	t.Parallel()

	_, f := serve(t, nil)

	forgetest.TestForgeAbilities(t, f, []forge.Ability{
		forge.AbilityStatuses, forge.AbilityOpener, forge.AbilityAssignees, forge.AbilityAssociation, forge.AbilityReadyMarks, forge.AbilityAncestry, forge.AbilityTrees, forge.AbilityReviews, forge.AbilityThreadResolve, forge.AbilityTags,
	})
}

func TestForge_NeedNamesEachMissingAbility(t *testing.T) {
	t.Parallel()

	_, f := serve(t, nil)

	require.NoError(t, forge.Need(t.Context(), f, forge.AbilityStatuses, forge.AbilityOpener, forge.AbilityTrees))

	err := forge.Need(t.Context(), f, forge.AbilityAlerts, forge.AbilityStacks, forge.AbilitySyncer, forge.AbilityQueue, forge.AbilityLogs, forge.AbilityHolders)
	require.ErrorIs(t, err, forge.ErrNoCapability)

	for _, missing := range []forge.Ability{forge.AbilityAlerts, forge.AbilityStacks, forge.AbilitySyncer, forge.AbilityQueue, forge.AbilityLogs, forge.AbilityHolders} {
		require.ErrorContains(t, err, string(missing))
	}
}
