package agent_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
)

// The key and the address of the model server of these tests.
const (
	serverKey  = "model-server-key-0123456789"
	serverBase = "http://127.0.0.1:4000"
)

// geminiRun runs one step of a fake gemini that prints its arguments and its variables of the model server, with no sandbox.
func geminiRun(t *testing.T, change func(*agent.Spec)) (agent.Result, string) {
	t.Helper()

	dir := t.TempDir()
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 0.72.0; exit 0; fi\ncat > /dev/null\n" +
		"echo \"args=$*\"\necho \"url=$GOOGLE_GEMINI_BASE_URL\"\necho \"key=$GEMINI_API_KEY\"\necho \"said=$GEMINI_API_KEY\" >&2\n"
	require.NoError(t, exectest.Write(filepath.Join(dir, "gemini"), script))
	require.NoError(t, os.Mkdir(filepath.Join(dir, ".gemini"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".gemini", "settings.json"), []byte(`{"security":{"auth":{"selectedType":"gemini-api-key"}}}`), 0o600))

	log := &bytes.Buffer{}
	spec := agent.Spec{
		Adapter: gemini.New("/no/settings.json"), Runner: model.Runner{Name: "r", Agent: gemini.Name, ConfigDir: dir},
		ConfigFolder: dir, Dir: dir, Prompt: "go", Env: map[string]string{"PATH": dir + ":/bin:/usr/bin", "MODEL_SERVER_KEY": serverKey}, Log: log,
	}
	change(&spec)

	result := agent.Runner{}.Run(context.Background(), spec)

	return result, log.String()
}

func TestRunner_ARunnerWithAModelServerGivesTheCLIItsAddressAndItsKeyAndPrintsNoKey(t *testing.T) {
	t.Parallel()

	result, log := geminiRun(t, func(s *agent.Spec) { s.Runner.BaseURL, s.Runner.APIKeyEnv = serverBase, "MODEL_SERVER_KEY" })

	require.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
	assert.Contains(t, log, "url="+serverBase+"\n")
	assert.Contains(t, log, "key=")
	assert.NotContains(t, log, serverKey)
	assert.NotContains(t, log, "key=none")
	assert.Contains(t, result.Stderr, "said=")
	assert.NotContains(t, result.Stderr, serverKey)
}

func TestRunner_ARunnerWithAModelServerAndNoKeyGivesGeminiAPlaceholder(t *testing.T) {
	t.Parallel()

	_, log := geminiRun(t, func(s *agent.Spec) { s.Runner.BaseURL = serverBase })

	assert.Contains(t, log, "key=none\n")
}

func TestRunner_ARunnerWithNoModelServerGivesTheCLINeitherVariable(t *testing.T) {
	t.Parallel()

	_, log := geminiRun(t, func(*agent.Spec) {})

	assert.Contains(t, log, "url=\nkey=\n")
}

func TestRunner_ARunWhoseKeyVariableIsNotSetDoesNotStart(t *testing.T) {
	t.Parallel()

	result, log := geminiRun(t, func(s *agent.Spec) { s.Runner.BaseURL, s.Runner.APIKeyEnv = serverBase, "OTHER_SERVER_KEY" })

	assert.Equal(t, agent.OutcomeNotStarted, result.Outcome)
	assert.Contains(t, result.Note, "OTHER_SERVER_KEY")
	assert.Empty(t, log)
}
