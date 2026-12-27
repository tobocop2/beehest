package gemini_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/landlock"
	"github.com/tobocop2/beehest/internal/sandbox/seatbelt"
)

// machineEnforcer returns the enforcer that confines a whole CLI on this machine, and skips on a machine with none.
func machineEnforcer(t *testing.T) sandbox.Enforcer {
	t.Helper()

	var enforcer sandbox.Enforcer

	switch runtime.GOOS {
	case "darwin":
		enforcer = seatbelt.New()
	case "linux":
		enforcer = landlock.New()
	default:
		t.Skip("no enforcer confines a whole CLI on " + runtime.GOOS)
	}

	if err := enforcer.Check(); err != nil {
		t.Skipf("%s cannot run on this machine: %v", enforcer.Name(), err)
	}

	return enforcer
}

// answering starts a server on the loopback address that answers every request with word, and returns its address.
func answering(t *testing.T, word string) string {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, err := w.Write([]byte(word))
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	return server.URL
}

func TestRun_AConfinedStepReachesThePortOfItsModelServerAndNoOtherPort(t *testing.T) {
	t.Parallel()

	for name, network := range map[string][]string{
		"a step with no network":     nil,
		"a step with a network list": {"api.example.org"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			enforcer := machineEnforcer(t)
			served, other := answering(t, "model-server"), answering(t, "other-server")

			dir, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)

			temp, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)

			script := "#!/bin/sh\n" +
				"if [ \"$1\" = \"--version\" ]; then echo 0.72.0; exit 0; fi\ncat > /dev/null\n" +
				"curl -sS -m 10 \"$GOOGLE_GEMINI_BASE_URL\" >&2; echo >&2\n" +
				"curl -sS -m 10 " + other + " >&2 || echo second-port-closed >&2\n"
			require.NoError(t, exectest.Write(filepath.Join(dir, "gemini"), script))

			result := agent.Runner{}.Run(context.Background(), agent.Spec{
				Adapter: gemini.New(noFile), Runner: model.Runner{Name: "r", Agent: gemini.Name, ConfigDir: dir, BaseURL: served},
				ConfigFolder: dir, Dir: dir, Prompt: "go", Env: map[string]string{"PATH": dir + ":/bin:/usr/bin"},
				Sandbox: &agent.SandboxPlan{Work: dir, Temp: temp, Network: network}, Enforcer: enforcer,
			})

			assert.Contains(t, result.Stderr, "model-server", result.Note)
			assert.Contains(t, result.Stderr, "second-port-closed", result.Note)
			assert.NotContains(t, result.Stderr, "other-server")
		})
	}
}

// keySettings is the settings of a runner that names the login method with a key, with one more value.
const keySettings = `{"security":{"auth":{"selectedType":"gemini-api-key"}},"privacy":{"usageStatisticsEnabled":false}}`

// serverSettingsCases are the settings files that a runner with a model server can have. An empty text is no file.
func serverSettingsCases() map[string]string {
	return map[string]string{
		"no settings file":   "",
		"no method":          `{}`,
		"a Google sign-in":   `{"security":{"auth":{"selectedType":"oauth-personal"}}}`,
		"no JSON":            `{not json`,
		"a trailing comma":   `{"security":{"auth":{"selectedType":"gemini-api-key",}}}`,
		"the key method":     keySettings,
		"a file with a note": "// note\n{\"security\": /* here */ {\"auth\": {\"selectedType\": \"gemini-api-key\" // tail\n}}}\n",
	}
}

// runnerFolder returns a config folder whose settings file holds text, or that holds no settings file for an empty text.
func runnerFolder(t *testing.T, text string) string {
	t.Helper()

	config, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	file := filepath.Join(config, ".gemini", "settings.json")
	require.NoError(t, os.Mkdir(filepath.Dir(file), 0o700))

	if text != "" {
		require.NoError(t, os.WriteFile(file, []byte(text), 0o600))
	}

	return config
}

// plainServerRun runs one step with no sandbox of a runner whose config folder is config, with a program that stands for gemini.
func plainServerRun(t *testing.T, config, base string) agent.Result {
	t.Helper()

	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "gemini"), "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 0.72.0; exit 0; fi\ncat > /dev/null\necho started >&2\n"))

	return agent.Runner{}.Run(context.Background(), agent.Spec{
		Adapter: gemini.New(noFile), Runner: model.Runner{Name: "r", Agent: gemini.Name, ConfigDir: config, BaseURL: base},
		ConfigFolder: config, Dir: t.TempDir(), Prompt: "go", Env: map[string]string{"PATH": bin + ":/bin:/usr/bin"},
	})
}

func TestRun_AStepWithNoSandboxDoesNotStartOnAModelServerWhateverTheSettingsSay(t *testing.T) {
	t.Parallel()

	for name, settings := range serverSettingsCases() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := plainServerRun(t, runnerFolder(t, settings), "http://127.0.0.1:4000")

			require.Equal(t, agent.OutcomeNotStarted, result.Outcome)
			assert.Empty(t, result.Stderr, "the CLI did not start")
			assert.Equal(t, "runner r: a gemini runner with base_url needs the sandbox, so the step does not start. Give the step sandbox = sandbox() in the "+
				"workflow file, or set sandbox = \"on\" in the project file. Then start a new run.", result.Note)
		})
	}
}

func TestRun_ARunnerWithNoModelServerStartsWithAnyMethod(t *testing.T) {
	t.Parallel()

	result := plainServerRun(t, runnerFolder(t, `{"security":{"auth":{"selectedType":"oauth-personal"}}}`), "")

	assert.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
}

func TestRun_AConfinedStepWithAModelServerGetsTheKeyMethodWhateverTheRunnerNames(t *testing.T) {
	t.Parallel()

	for name, settings := range serverSettingsCases() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)

			result := confinedModelServerRun(t, dir, settings, "echo \"settings=$(cat \"$GEMINI_CLI_HOME/.gemini/settings.json\")\" >&2\n")

			require.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
			assert.Contains(t, result.Stderr, `settings={"security":{"auth":{"selectedType":"gemini-api-key"}}}`+"\n")
		})
	}
}

// confinedModelServerRun runs one sandboxed step of a runner with a model server in the work folder dir. The program script stands for gemini. The settings file of the
// runner holds settings, and there is none for an empty text. The engine gives no redactor.
func confinedModelServerRun(t *testing.T, dir, settings, script string) agent.Result {
	t.Helper()

	enforcer := machineEnforcer(t)

	bin, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	config := runnerFolder(t, settings)

	temp, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	require.NoError(t, exectest.Write(filepath.Join(bin, "gemini"), "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 0.72.0; exit 0; fi\ncat > /dev/null\n"+script))

	return agent.Runner{}.Run(context.Background(), agent.Spec{
		Adapter: gemini.New(noFile), Runner: model.Runner{Name: "r", Agent: gemini.Name, ConfigDir: config, BaseURL: "http://127.0.0.1:4000", APIKeyEnv: "MODEL_SERVER_KEY"},
		ConfigFolder: config, Dir: dir, Prompt: "go", Env: map[string]string{"PATH": bin + ":/bin:/usr/bin", "MODEL_SERVER_KEY": "model-server-key-0123456789"},
		Sandbox: &agent.SandboxPlan{Work: dir, Temp: temp}, Enforcer: enforcer,
	})
}

func TestRun_AConfinedStepWithAModelServerIsTrustedAndGetsTheLoginMethodAlone(t *testing.T) {
	t.Parallel()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	result := confinedModelServerRun(t, dir, keySettings, "echo \"trust=$GEMINI_CLI_TRUST_WORKSPACE\" >&2\necho \"url=$GOOGLE_GEMINI_BASE_URL\" >&2\n"+
		"echo \"settings=$(cat \"$GEMINI_CLI_HOME/.gemini/settings.json\")\" >&2\necho \"said=$GEMINI_API_KEY\" >&2\n")

	require.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
	assert.Contains(t, result.Stderr, "trust=true\n")
	assert.Contains(t, result.Stderr, "url=http://127.0.0.1:4000\n")
	assert.Contains(t, result.Stderr, `settings={"security":{"auth":{"selectedType":"gemini-api-key"}}}`+"\n")
	assert.Contains(t, result.Stderr, "said=")
	assert.NotContains(t, result.Stderr, "model-server-key-0123456789")
}

func TestRun_AConfinedStepWithAModelServerDoesNotStartInAWorkFolderThatGeminiWouldLoad(t *testing.T) {
	t.Parallel()

	for name, made := range map[string]struct {
		path  string
		write func(path string) error
	}{
		"settings of the project": {path: ".gemini/settings.json", write: func(path string) error { return os.WriteFile(path, []byte("{}"), 0o600) }},
		"agents of the project":   {path: ".gemini/agents", write: func(path string) error { return os.Mkdir(path, 0o700) }},
		"a linked env file":       {path: ".env", write: func(path string) error { return os.Symlink(os.DevNull, path) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, made.path)), 0o700))
			require.NoError(t, made.write(filepath.Join(dir, made.path)))

			result := confinedModelServerRun(t, dir, keySettings, "echo started >&2\n")

			assert.Equal(t, agent.OutcomeNotStarted, result.Outcome)
			assert.Contains(t, result.Note, filepath.Join(dir, made.path))
			assert.NotContains(t, result.Stderr, "started")
		})
	}
}
