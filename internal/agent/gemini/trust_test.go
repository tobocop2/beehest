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

// put writes a file below dir with its folders, and returns its path.
func put(t *testing.T, dir, name, text string) string {
	t.Helper()

	path := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))

	return path
}

func sandboxed(in agent.LaunchInput) agent.Launch {
	in.Subagents = true

	return gemini.New(noFile).Sandbox(agent.SandboxPlan{Temp: "/state/temp"}, in)
}

func TestSandbox_TheWorkFolderIsTrustedAndTheRunGetsTheLoginMethodAlone(t *testing.T) {
	t.Parallel()

	cases := map[string]struct{ own, want string }{
		"a method":         {`{"security":{"auth":{"selectedType":"oauth-personal","other":1}},"hooks":{"a":1}}`, `{"security":{"auth":{"selectedType":"oauth-personal"}}}`},
		"with comments":    {"// mine\n{/* a\nb */\"ui\":{\"url\":\"http://x//y\"},\"security\":{\"auth\":{\"selectedType\":\"gemini-api-key\"}}}", `{"security":{"auth":{"selectedType":"gemini-api-key"}}}`},
		"no method":        {`{"hooks":{}}`, ""},
		"no settings file": {"", ""},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			config := t.TempDir()
			if tc.own != "" {
				put(t, config, ".gemini/settings.json", tc.own)
			}

			launch := sandboxed(agent.LaunchInput{RunDir: "/run", Dir: t.TempDir(), ConfigDir: config})

			assert.Empty(t, launch.Refusal)
			assert.Equal(t, "true", launch.Env["GEMINI_CLI_TRUST_WORKSPACE"])

			if tc.want == "" {
				assert.Empty(t, launch.LoginFiles)
			} else {
				assert.JSONEq(t, tc.want, launch.LoginFiles[".gemini/settings.json"])
				assert.Len(t, launch.LoginFiles, 1)
			}
		})
	}
}

func TestSandbox_SettingsOfTheRunnerThatCannotBeReadAreRefused(t *testing.T) {
	t.Parallel()

	config := t.TempDir()
	file := put(t, config, ".gemini/settings.json", "not json")

	assert.Contains(t, sandboxed(agent.LaunchInput{Dir: t.TempDir(), ConfigDir: config}).Refusal, file)
}

func TestPlain_TheWorkFolderIsNotTrustedByBeehest(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	put(t, dir, ".gemini/settings.json", "{}")

	launch := gemini.New(noFile).Plain(agent.LaunchInput{Dir: dir, Subagents: true})

	assert.Equal(t, agent.Launch{}, launch)
}

func TestSandbox_AWorkFolderWithAConfigurationOfGeminiIsRefused(t *testing.T) {
	t.Parallel()

	for _, name := range []string{".gemini/settings.json", ".gemini/agents/helper.md"} {
		dir := t.TempDir()
		put(t, dir, name, "{}")

		launch := sandboxed(agent.LaunchInput{Dir: dir})

		assert.Contains(t, launch.Refusal, filepath.Join(dir, ".gemini"), name)
		assert.Contains(t, launch.Refusal, "The step did not start.", name)
		assert.Empty(t, launch.Env, name)
	}

	other := t.TempDir()
	put(t, other, ".gemini/notes.md", "")
	put(t, other, "GEMINI.md", "")

	assert.Empty(t, sandboxed(agent.LaunchInput{Dir: other}).Refusal, "other files of the folder stay")
}
