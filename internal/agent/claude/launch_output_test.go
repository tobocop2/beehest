package claude_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
)

const outputFile = "/state/outputs/7.review/output.json"

// allowRules decodes the allow rules of the --settings JSON, the last argument of a launch.
func allowRules(t *testing.T, args []string) []string {
	t.Helper()

	var parsed struct {
		Permissions struct{ Allow []string }
	}

	require.NoError(t, json.Unmarshal([]byte(args[len(args)-1]), &parsed))

	return parsed.Permissions.Allow
}

func TestLaunch_AStepWithNoSandboxOpensItsOutputFileToTheFileTools(t *testing.T) {
	t.Parallel()

	args := claude.New(nil).Plain(agent.LaunchInput{RunDir: "/run", Write: []string{outputFile}}).Args

	assert.Equal(t, []string{"--add-dir", "/state/outputs/7.review"}, args[6:8], "the folder of the one output file is a working directory")
	assert.Equal(t, "--settings", args[8])
	assert.Equal(t, []string{"Read(//state/outputs/7.review/output.json)", "Edit(//state/outputs/7.review/output.json)"}, allowRules(t, args))
}

func TestLaunch_AStepWithNoEditsWritesItsOutputFileItselfSoThePromptAndTheAnswerDoNotChange(t *testing.T) {
	t.Parallel()

	in := agent.LaunchInput{RunDir: t.TempDir(), Write: []string{outputFile}}
	plan := agent.SandboxPlan{Work: "/work", Temp: "/tmp/box"}

	for name, launch := range map[string]agent.Launch{"plain": claude.New(nil).Plain(in), "sandbox": claude.New(nil).Sandbox(plan, in)} {
		assert.Empty(t, launch.PromptEnd, name)
		assert.Empty(t, launch.AnswerFile, name)
	}
}

func TestLaunch_AStepWithNoOutputFileAddsOnlyTheDeniedToolsAndTheAttributionSetting(t *testing.T) {
	t.Parallel()

	launch := claude.New(nil).Plain(agent.LaunchInput{RunDir: "/run"})

	assert.Equal(t, []string{"--setting-sources", "", "--disallowedTools", "Agent", "Task", "Workflow", "--settings", `{"attribution":{"commit":"","pr":"","sessionUrl":false}}`}, launch.Args)
	assert.Equal(t, map[string]string{"CLAUDE_CODE_DISABLE_BUNDLED_SKILLS": "1"}, launch.Env)
	assert.Empty(t, launch.Files)
}

func TestLaunch_ThePlainLaunchAndTheSandboxOpenTheOutputFileByTheSameRules(t *testing.T) {
	t.Parallel()

	adapter := claude.New(nil)
	plain := allowRules(t, adapter.Plain(agent.LaunchInput{RunDir: "/run", Write: []string{outputFile}}).Args)
	boxed := allowRules(t, adapter.Sandbox(plan(), agent.LaunchInput{RunDir: "/run", Write: []string{outputFile}}).Args)

	assert.Equal(t, plain, boxed[:len(plain)], "one function writes the rules for every mode")
}
