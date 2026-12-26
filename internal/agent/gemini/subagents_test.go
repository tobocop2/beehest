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

// noFile is the system policy folder of a machine that has none.
const noFile = "/no/system/policies"

const denySubagents = "[[rule]]\ntoolName = \"invoke_agent\"\ndecision = \"deny\"\npriority = 100\n"

func TestSystemPolicies_IsTheFolderThatGeminiReadsOnEachSystem(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "/etc/gemini-cli/policies", gemini.SystemPolicies("linux"))
	assert.Equal(t, "/Library/Application Support/GeminiCli/policies", gemini.SystemPolicies("darwin"))
	assert.Equal(t, `C:\ProgramData\gemini-cli\policies`, gemini.SystemPolicies("windows"))
}

func TestPlain_ARunThatMayStartNoSubagentGetsAPolicyThatDeniesTheTool(t *testing.T) {
	t.Parallel()

	launch := gemini.New(noFile).Plain(agent.LaunchInput{RunDir: "/run"})

	assert.Equal(t, agent.Launch{
		Args:  []string{"--admin-policy", "/run/gemini-policy.toml"},
		Files: map[string]string{"gemini-policy.toml": denySubagents},
	}, launch)
}

func TestLaunch_OnePolicyFileHoldsTheSubagentRuleAndTheSkillRule(t *testing.T) {
	t.Parallel()

	launch := gemini.New(noFile).Plain(agent.LaunchInput{RunDir: "/run", Skills: []string{"/home/o/.gemini/skills/review"}})

	assert.Equal(t, []string{"--admin-policy", "/run/gemini-policy.toml"}, launch.Args)
	assert.Contains(t, launch.Files["gemini-policy.toml"], denySubagents+"\n[[rule]]\ntoolName = \"activate_skill\"")
}

func TestPlain_AMachineWithASystemPolicyRefusesARunThatMayStartNoSubagent(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		file   string
		starts bool
	}{
		"a policy":          {"site.toml", false},
		"another file only": {"readme.txt", true},
		"no file":           {"", true},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			folder := t.TempDir()
			if tc.file != "" {
				require.NoError(t, os.WriteFile(filepath.Join(folder, tc.file), nil, 0o600))
			}

			launch := gemini.New(folder).Plain(agent.LaunchInput{RunDir: "/run"})

			if tc.starts {
				assert.Empty(t, launch.Refusal)
				assert.Contains(t, launch.Files, "gemini-policy.toml")
			} else {
				assert.Contains(t, launch.Refusal, folder)
				assert.Contains(t, launch.Refusal, "subagents = True")
				assert.Empty(t, launch.Args)
			}

			assert.Equal(t, agent.Launch{}, gemini.New(folder).Plain(agent.LaunchInput{RunDir: "/run", Subagents: true}))
		})
	}
}
