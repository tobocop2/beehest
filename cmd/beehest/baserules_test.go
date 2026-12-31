package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

func TestRoundWrites_BaseRulesAreThoseOfAProjectWithCredentialsOnly(t *testing.T) {
	t.Parallel()

	writes := func(built forge.Forge, credentials bool) roundWrites {
		pull := roundPulls(built, "")

		if credentials {
			project := pull.projects["p"]
			project.Credentials = map[model.Role]model.Credential{model.RoleWriter: {}}
			pull.projects["p"] = project
		}

		return roundWrites{pulls: pull}
	}

	require.NoError(t, writes(plainForge{}, false).BaseRules(t.Context(), "p", "main", "go on"))
	require.ErrorContains(t, writes(plainForge{}, true).BaseRules(t.Context(), "p", "main", "go on"), "cannot read the protection of the base main")
	require.ErrorContains(t, writes(&landForge{}, true).BaseRules(t.Context(), "p", "main", "go on"), "does not require a pull request and")
	require.ErrorIs(t, writes(plainForge{}, true).BaseRules(t.Context(), "nope", "main", "go on"), errUnknownProject)

	broken := writes(plainForge{}, true)
	broken.pulls.forge = func(model.Project) (forge.Forge, error) { return nil, errRoundForge }
	broken.pulls.projects = map[string]config.Project{"p": broken.pulls.projects["p"]}

	require.ErrorIs(t, broken.BaseRules(t.Context(), "p", "main", "go on"), errRoundForge)
}
