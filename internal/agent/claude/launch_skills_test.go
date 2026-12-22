package claude_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
)

const reviewSkillFolder = "/home/o/login/skills/review"

func TestLaunch_AStepWithNoSandboxGetsThePluginFolderOfItsSkills(t *testing.T) {
	t.Parallel()

	launch := claude.New(nil).Plain(agent.LaunchInput{RunDir: "/run", Skills: []string{reviewSkillFolder}})

	assert.Equal(t, []string{"--setting-sources", "", "--disallowedTools", "Agent", "Task", "Workflow", "--add-dir", "/run/skills-plugin", "--plugin-dir", "/run/skills-plugin", "--settings", attributionSettings}, launch.Args, "the plugin folder is a working directory, so the Read tool reads the files of a skill")
	assert.Equal(t, map[string]string{"skills-plugin/skills/review": reviewSkillFolder}, launch.Copies)
	assert.Contains(t, launch.Files["skills-plugin/.claude-plugin/plugin.json"], `"name":"beehest-skills"`)
}

func TestLaunch_AStepWithOutputFileAndSkillsKeepsTheRulesAndThePlugin(t *testing.T) {
	t.Parallel()

	launch := claude.New(nil).Plain(agent.LaunchInput{RunDir: "/run", Write: []string{outputFile}, Skills: []string{reviewSkillFolder}})
	flags, settings := settingsOf(t, launch.Args)

	assert.Equal(t, []string{"--setting-sources", "", "--disallowedTools", "Agent", "Task", "Workflow", "--add-dir", "/state/outputs/7.review", "/run/skills-plugin", "--plugin-dir", "/run/skills-plugin"}, flags)
	assert.Contains(t, settings, "permissions")
	assert.Len(t, launch.Copies, 1)
}

func TestLaunch_APlainStepWithNoSkillsGetsNoPluginFolder(t *testing.T) {
	t.Parallel()

	launch := claude.New(nil).Plain(agent.LaunchInput{RunDir: "/run"})

	assert.NotContains(t, launch.Args, "--plugin-dir")
	assert.Empty(t, launch.Copies)
	assert.Empty(t, launch.Files["skills-plugin/.claude-plugin/plugin.json"])
}

func TestLaunch_EveryStepWithNoSandboxEmptiesTheSettingSourcesAndCarriesItsSettingsInOneObject(t *testing.T) {
	t.Parallel()

	for name, launch := range map[string]agent.Launch{
		"plain":  claude.New(nil).Plain(agent.LaunchInput{RunDir: "/run"}),
		"output": claude.New(nil).Plain(agent.LaunchInput{RunDir: "/run", Write: []string{outputFile}}),
		"skills": claude.New(nil).Plain(agent.LaunchInput{RunDir: "/run", Skills: []string{reviewSkillFolder}}),
	} {
		flags, settings := settingsOf(t, launch.Args)

		require.GreaterOrEqual(t, len(flags), 2, name)
		assert.Equal(t, []string{"--setting-sources", ""}, flags[:2], name)
		assert.Equal(t, 1, countOf(launch.Args, "--settings"), name)

		for key := range settings {
			assert.Contains(t, []string{"attribution", "permissions"}, key, name+": the settings carry only what the engine resolves")
		}
	}
}
