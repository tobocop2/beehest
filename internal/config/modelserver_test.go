package config_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

// serverRegistry is registry with the two agents whose runners take a base_url.
func serverRegistry() config.Adapters {
	adapters := registry()
	adapters.Agents["codex"] = &config.Entry{BaseURL: true}
	adapters.Agents["gemini"] = &config.Entry{BaseURL: true}

	return adapters
}

func loadRunnerLine(t *testing.T, line string) ([]model.Runner, error) {
	t.Helper()

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, config.RunnersFileName), line+"\n")

	return config.LoadRunners(dir, serverRegistry())
}

func TestLoadRunners_ReadsTheModelServerOfARunner(t *testing.T) {
	t.Parallel()

	got, err := loadRunnerLine(t, `runner(name = "local", agent = "codex", base_url = "http://127.0.0.1:4000/v1", api_key_env = "MODEL_SERVER_KEY")`)

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "http://127.0.0.1:4000/v1", got[0].BaseURL)
	assert.Equal(t, "MODEL_SERVER_KEY", got[0].APIKeyEnv)

	got, err = loadRunnerLine(t, `runner(name = "open", agent = "gemini", base_url = "http://127.0.0.1:4000")`)

	require.NoError(t, err, "a server that takes no key needs no api_key_env")
	require.Len(t, got, 1)
	assert.Empty(t, got[0].APIKeyEnv)
}

func TestLoadRunners_RefusesAModelServerThatARunnerCannotUse(t *testing.T) {
	t.Parallel()

	for line, reason := range map[string]string{
		`runner(name = "r", agent = "claude", base_url = "http://127.0.0.1:4000")`:                                    "takes no `base_url`. Only a runner of these agents takes one: codex, gemini.",
		`runner(name = "r", agent = "opencode", base_url = "http://127.0.0.1:4000")`:                                  "takes no `base_url`",
		`runner(name = "r", agent = "codex", api_key_env = "MODEL_SERVER_KEY")`:                                       "the runner has no `base_url`",
		`runner(name = "r", agent = "codex", base_url = "")`:                                                          "base_url",
		`runner(name = "r", agent = "codex", base_url = "http://me:hunter2hunter2@127.0.0.1:4000")`:                   "`base_url`: it holds a user name",
		`runner(name = "r", agent = "gemini", base_url = "http://127.0.0.1:4000", api_key_env = "sk-hunter2hunter2")`: "`api_key_env`: write the name of a variable",
		`runner(name = "r", agent = "gemini", base_url = "http://127.0.0.1:4000", api_key = "hunter2hunter2")`:        "api_key",
	} {
		_, err := loadRunnerLine(t, line)

		require.ErrorContains(t, err, reason, line)
		assert.NotContains(t, err.Error(), "hunter2", line)
	}
}

func TestLoad_RefusesTheKeyVariableOfARunnerInGateEnv(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, config.RunnersFileName), `runner(name = "r", agent = "codex", base_url = "http://127.0.0.1:4000", api_key_env = "MODEL_SERVER_KEY")`+"\n")
	writeFile(t, filepath.Join(dir, "projects", "demo.star"), call(goodProject+`, gate_env = ["MODEL_SERVER_KEY"]`))

	_, problems := config.LoadFolder(dir, map[string]string{}, serverRegistry())

	require.NotEmpty(t, problems)
	assert.Contains(t, problems.Error(), "gate_env lists MODEL_SERVER_KEY, which no gate in the sandbox gets")
}

// settingsRegistry is serverRegistry with a gemini agent that refuses the runner named bad, and an opencode agent that says where its CLI reads the address.
func settingsRegistry() config.Adapters {
	adapters := serverRegistry()
	adapters.Agents["gemini"] = &config.Entry{BaseURL: true, ServerProblem: func(runner model.Runner) string {
		if runner.Name == "bad" {
			return "runner bad: write the method."
		}

		return ""
	}}
	adapters.Agents["opencode"] = &config.Entry{NoBaseURLNote: "It reads its own file."}

	return adapters
}

func TestLoadFolder_RefusesTheSettingsOfARunnerOnlyWhenAProjectHasNoSandbox(t *testing.T) {
	t.Parallel()

	for sandbox, refused := range map[string]bool{"off": true, "on": false} {
		t.Run(sandbox, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, config.RunnersFileName),
				`runner(name = "bad", agent = "gemini", base_url = "http://127.0.0.1:4000")`+"\n"+
					`runner(name = "good", agent = "gemini", base_url = "http://127.0.0.1:4000")`+"\n"+
					`runner(name = "c", agent = "codex")`+"\n")
			writeFile(t, filepath.Join(dir, "projects", "demo.star"), call(goodProject+`, sandbox = "`+sandbox+`"`))

			_, problems := config.LoadFolder(dir, map[string]string{}, settingsRegistry())

			if !refused {
				assert.Empty(t, problems)

				return
			}

			require.Len(t, problems, 1)
			assert.Equal(t, filepath.Join(dir, "projects", "demo.star")+` sets sandbox = "off", and runner bad: write the method.`, problems[0].Error())
		})
	}
}

func TestLoadRunners_NamesWhereACLIReadsTheAddressOnlyForItsAgent(t *testing.T) {
	t.Parallel()

	for agent, want := range map[string]string{"claude": "Remove it.", "opencode": "Remove it. It reads its own file."} {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, config.RunnersFileName), `runner(name = "r", agent = "`+agent+`", base_url = "http://127.0.0.1:4000")`+"\n")

		_, err := config.LoadRunners(dir, settingsRegistry())

		require.Error(t, err, agent)
		assert.True(t, strings.HasSuffix(err.Error(), want), "%s: %v", agent, err)
	}
}
