package gitlab_test

import (
	"testing"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgetest"
	"github.com/tobocop2/beehest/internal/forge/gitlab"
)

// conformanceForge is the forge over the fake GitLab. A broken fake fails every call.
func conformanceForge(t *testing.T, broken bool) forge.Forge {
	t.Helper()

	f, err := gitlab.New(repo, "", newServer(t, broken))
	if err != nil {
		t.Fatal(err)
	}

	return f
}

func TestForge_ConformsToForge(t *testing.T) {
	t.Parallel()

	forgetest.TestForge(t, conformanceForge)
}

func TestForge_AnswersEveryHoleOfAFakeAsAnIncompletePull(t *testing.T) {
	t.Parallel()

	forgetest.TestForgeHoles(t, conformanceForge)
}

func TestForge_DeclaresItsAbilities(t *testing.T) {
	t.Parallel()

	declared := []forge.Ability{
		forge.AbilityStatuses, forge.AbilityOpener, forge.AbilityAssignees, forge.AbilityAssociation, forge.AbilityAncestry, forge.AbilityLogs, forge.AbilityAlerts,
	}

	forgetest.TestForgeAbilities(t, conformanceForge(t, false), declared)
}
