package cli_test

import (
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// uncappedRound is the reason that a run of one item gives the engine for a refusal of a round, with runners as runners.star and env added to the environment.
func uncappedRound(t *testing.T, runners string, env map[string]string) (why, folder string) {
	t.Helper()

	rig := newRig(t)
	writeConfig(t, rig.dir, "runners.star", runners+validRunners)

	for name, value := range env {
		rig.env[name] = value
	}

	code, _, stderr := rig.execute(t.Context(), "run", "12")
	require.Equal(t, 0, code, stderr)

	return rig.options.UncappedRound, rig.dir
}

func TestOptions_OnlyAWeekCapOrTheSettingForNoCapLetsARoundStart(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name    string
		runners string
		env     map[string]string
		refused bool
	}{
		{name: "no cap", refused: true},
		{name: "a cap of one step", runners: "agents(max_budget_usd = 5)\n", refused: true},
		{name: "a cap of one item run", runners: "agents(max_run_budget_usd = 5)\n", refused: true},
		{name: "a cap of one item tree", runners: "agents(max_tree_budget_usd = 5)\n", refused: true},
		{name: "the three caps below the week", runners: "agents(max_budget_usd = 5, max_run_budget_usd = 5, max_tree_budget_usd = 5)\n", refused: true},
		{name: "a week cap of 0", runners: "agents(max_week_budget_usd = 0)\n", refused: true},
		{name: "the setting off", runners: "agents(allow_uncapped_rounds = False)\n", refused: true},
		{name: "a week cap", runners: "agents(max_week_budget_usd = 300)\n"},
		{name: "the setting", runners: "agents(allow_uncapped_rounds = True)\n"},
		{name: "a week cap from the environment", env: map[string]string{"BEEHEST_AGENTS_MAX_WEEK_BUDGET_USD": "300"}},
		{name: "the setting from the environment", env: map[string]string{"BEEHEST_AGENTS_ALLOW_UNCAPPED_ROUNDS": "true"}},
		{name: "the environment turns the setting off", runners: "agents(allow_uncapped_rounds = True)\n", env: map[string]string{"BEEHEST_AGENTS_ALLOW_UNCAPPED_ROUNDS": "false"}, refused: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			why, _ := uncappedRound(t, test.runners, test.env)

			assert.Equal(t, test.refused, why != "", why)
		})
	}
}

// Each key and each variable that the message names lets a round start when the user writes it as the message says, in the file that the message names.
func TestOptions_EachWayThatTheRefusalOfARoundNamesLetsItStart(t *testing.T) {
	t.Parallel()

	why, folder := uncappedRound(t, "", nil)

	file := filepath.Join(folder, "runners.star")
	assert.Contains(t, why, file)

	keys := regexp.MustCompile(`(max_week_budget_usd|allow_uncapped_rounds) = \w+`).FindAllString(why, -1)
	variables := regexp.MustCompile(`(BEEHEST_AGENTS_[A-Z_]+)=(\w+)`).FindAllStringSubmatch(why, -1)
	require.Len(t, keys, 2, why)
	require.Len(t, variables, 2, why)

	for _, key := range keys {
		after, _ := uncappedRound(t, "agents("+key+")\n", nil)
		assert.Empty(t, after, key)
	}

	for _, variable := range variables {
		after, _ := uncappedRound(t, "", map[string]string{variable[1]: variable[2]})
		assert.Empty(t, after, variable[0])
	}

	for _, key := range []string{"max_budget_usd", "max_run_budget_usd", "max_tree_budget_usd"} {
		assert.Contains(t, why, key, "the message says which caps do not limit a round")
	}
}

// The line that init writes for the caps lets a round start once the "#" is gone, and so does the key that the comment above it names.
func TestOptions_TheCapLineOfInitLetsARoundStart(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	checkRepo(t)

	code, _, stderr := initWith(t, agentPath(t, "claude"), confDir)
	require.Equal(t, 0, code, stderr)

	text := readText(t, filepath.Join(confDir, "runners.star"))
	line := regexp.MustCompile(`(?m)^# (agents\(.*\))$`).FindStringSubmatch(text)
	require.Len(t, line, 2, text)

	why, _ := uncappedRound(t, line[1]+"\n", nil)
	assert.Empty(t, why)

	key := regexp.MustCompile(`allow_uncapped_rounds = True`).FindString(text)
	require.NotEmpty(t, key, text)

	why, _ = uncappedRound(t, "agents("+key+")\n", nil)
	assert.Empty(t, why)
}
