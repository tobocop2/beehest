package gemini_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/gemini"
)

// noFile is the system settings file of a machine that has none.
const noFile = "/no/system/settings.json"

func TestSystemSettings_IsThePathThatGeminiReadsOnEachSystem(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "/etc/gemini-cli/settings.json", gemini.SystemSettings("linux"))
	assert.Equal(t, "/Library/Application Support/GeminiCli/settings.json", gemini.SystemSettings("darwin"))
	assert.Equal(t, `C:\ProgramData\gemini-cli\settings.json`, gemini.SystemSettings("windows"))
}

func TestPlain_ARunThatMayStartNoSubagentGetsASystemSettingsFileAndKeepsTheDefaultsOfTheMachine(t *testing.T) {
	t.Parallel()

	launch := gemini.New(noFile).Plain(agent.LaunchInput{RunDir: "/run"})

	assert.JSONEq(t, `{"experimental":{"enableAgents":false},"tools":{"exclude":["invoke_agent"]}}`, launch.Files["gemini-system-settings.json"])
	assert.Equal(t, map[string]string{
		"GEMINI_CLI_SYSTEM_SETTINGS_PATH": "/run/gemini-system-settings.json",
		"GEMINI_CLI_SYSTEM_DEFAULTS_PATH": "/no/system/system-defaults.json",
	}, launch.Env)
	assert.Empty(t, launch.Refusal)
}

func TestSandbox_ARunThatMayStartNoSubagentKeepsTheVariablesOfTheSandbox(t *testing.T) {
	t.Parallel()

	launch := gemini.New(noFile).Sandbox(agent.SandboxPlan{Temp: "/state/temp"}, agent.LaunchInput{RunDir: "/run"})

	assert.Len(t, launch.Env, 6)
	assert.Equal(t, "/state/temp/zsh", launch.Env["TMPPREFIX"])
	assert.Equal(t, "false", launch.Env["GEMINI_SANDBOX"])
	assert.Equal(t, "/run/gemini-system-settings.json", launch.Env["GEMINI_CLI_SYSTEM_SETTINGS_PATH"])
	assert.Contains(t, launch.Files, "gemini-system-settings.json")
}

func TestPlain_TheRunGetsACopyOfTheSettingsFileOfTheMachineOrIsRefused(t *testing.T) {
	t.Parallel()

	const on = `{"experimental":{"enableAgents":false},"tools":{"exclude":["web_fetch","invoke_agent"]},"other":1}`

	cases := map[string]struct {
		text   string
		starts bool
	}{
		"it holds the switch":       {on, true},
		"it says nothing":           {`{}`, false},
		"it turns the agents on":    {`{"experimental":{"enableAgents":true},"tools":{"exclude":["invoke_agent"]}}`, false},
		"it leaves the tool":        {`{"experimental":{"enableAgents":false}}`, false},
		"it leaves the feature":     {`{"tools":{"exclude":["invoke_agent"]}}`, false},
		"it is no JSON":             {"// a comment\n" + on, false},
		"it has a value of no kind": {`{"experimental":true}`, false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			machine := filepath.Join(t.TempDir(), "settings.json")
			require.NoError(t, os.WriteFile(machine, []byte(tc.text), 0o600))

			launch := gemini.New(machine).Plain(agent.LaunchInput{RunDir: "/run"})

			if tc.starts {
				assert.Equal(t, agent.Launch{
					Env: map[string]string{
						"GEMINI_CLI_SYSTEM_SETTINGS_PATH": "/run/gemini-system-settings.json",
						"GEMINI_CLI_SYSTEM_DEFAULTS_PATH": filepath.Join(filepath.Dir(machine), "system-defaults.json"),
					},
					Files: map[string]string{"gemini-system-settings.json": tc.text},
				}, launch, "the run reads a copy that keeps the policy of the machine")
			} else {
				assert.Empty(t, launch.Files, "a file of the run would drop the policy of the machine")
				assert.Empty(t, launch.Env)
				assert.Contains(t, launch.Refusal, machine)
				assert.Contains(t, launch.Refusal, `"exclude":["invoke_agent"]`)
				assert.Contains(t, launch.Refusal, "subagents = True")
			}

			assert.Equal(t, agent.Launch{}, gemini.New(machine).Plain(agent.LaunchInput{RunDir: "/run", Subagents: true}))
		})
	}
}

func TestPlain_ASettingsFileOfTheMachineThatCannotBeReadIsRefused(t *testing.T) {
	t.Parallel()

	assert.Contains(t, gemini.New(t.TempDir()).Plain(agent.LaunchInput{RunDir: "/run"}).Refusal, "The step did not start.")
}
