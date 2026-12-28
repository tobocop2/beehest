package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

func TestConfig_TheWholeHostIsRefusedWhereNoLockCanHoldIt(t *testing.T) {
	t.Parallel()

	local := hostProject + `,build_host = "local", host = host(disk_floor_gb = 50, slots = {"bench": "all"})`

	for name, test := range map[string]struct{ text, words string }{
		"slurm":              {clusterProject + `, host = host(provider = "slurm", disk_floor_gb = 50, slots = {"bench": "all"})`, "`host.slots` class \"bench\" is \"all\", and only the provider ssh takes it. Use a count."},
		"skypilot":           {clusterProject + ", host = " + hostCall(`, slots = {"bench": "all"}`), "`host.slots` class \"bench\" is \"all\", and only the provider ssh takes it. Use a count."},
		"local":              {local, "`host.slots` class \"bench\" is \"all\", and beehest cannot hold back the agents on this machine. Use a count."},
		"another case":       {clusterProject + ", host = " + sshCall(`, slots = {"bench": "ALL"}`), "`host.slots` class \"bench\" is \"ALL\", want a whole number from 0 up, or \"all\""},
		"an empty text":      {clusterProject + ", host = " + sshCall(`, slots = {"bench": ""}`), "`host.slots` class \"bench\" is \"\", want a whole number from 0 up, or \"all\""},
		"a number in a text": {clusterProject + ", host = " + sshCall(`, slots = {"bench": "1"}`), "`host.slots` class \"bench\" is \"1\", want a whole number from 0 up, or \"all\""},
		"a negative count":   {clusterProject + ", host = " + sshCall(`, slots = {"bench": -1}`), "`host.slots` class \"bench\" must be zero or above and at most 1048576; got -1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, problems := loadProjectText(t, call(test.text))

			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], config.ErrRefused)
			require.ErrorContains(t, problems[0], test.words)
		})
	}
}

func TestConfig_AClassWithTheCountAllTakesTheWholeHostAndRunsOneJobAtOnce(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(clusterProject+", host = "+sshCall(`, slots = {"bench": "all", "mutation": 2, "default": "all"}`)))
	require.Empty(t, problems)

	caps := config.SlotCaps(project.Host)
	require.Equal(t, 1, caps["bench"])
	require.Equal(t, 1, caps[model.DefaultClass])
	require.Equal(t, 2, caps["mutation"])
	require.Equal(t, model.WholeHostSlots, project.Host.Slots["bench"], "the read of the caps does not change the block")

	projects := map[string]config.Project{"p": project, "local": {Project: model.Project{Name: "local", BuildHost: config.LocalHost}}}
	require.True(t, config.TakesWholeHost(projects, project.BuildHost, "bench"))
	require.True(t, config.TakesWholeHost(projects, project.BuildHost, model.DefaultClass))
	require.False(t, config.TakesWholeHost(projects, project.BuildHost, "mutation"))
	require.False(t, config.TakesWholeHost(projects, project.BuildHost, model.GateClass), "a gate never takes the whole host")
	require.False(t, config.TakesWholeHost(projects, "other", "bench"))
}

func TestConfigValidate_ACountOfOneAndAllForOneClassOfAHostAreRefused(t *testing.T) {
	t.Parallel()

	cfg := config.DefaultConfig()
	cfg.Projects = map[string]config.Project{
		"one": slotProject("one", "gpu", nil, map[string]int{"bench": 1}),
		"two": slotProject("two", "gpu", nil, map[string]int{"bench": model.WholeHostSlots}),
	}

	problems := cfg.Validate()

	require.Len(t, problems, 1)
	require.ErrorContains(t, problems[0], `projects one and two both use host gpu and give a different count for the slot class "bench": 1 and "all"`)
}

func TestConfigValidate_ADefaultClassWithAllAndAProjectThatDoesNotNameTheClassAreRefused(t *testing.T) {
	t.Parallel()

	cfg := config.DefaultConfig()
	cfg.Projects = map[string]config.Project{
		"one": slotProject("one", "gpu", nil, map[string]int{model.DefaultClass: model.WholeHostSlots}),
		"two": slotProject("two", "gpu", nil, nil),
	}

	problems := cfg.Validate()

	require.Len(t, problems, 1)
	require.ErrorContains(t, problems[0], `projects one and two both use host gpu and give a different count for the slot class "default": "all" and 1`)
}
