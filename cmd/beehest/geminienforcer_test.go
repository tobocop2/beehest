package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

// Each file that the Gemini rows read holds a text that no other file holds, so a line of the report names the file that was read.
const (
	geminiOAuthText    = "L893-LOGIN-oauth-creds"
	geminiAccountsText = "L893-LOGIN-google-accounts"
	geminiSettingsText = "L893-SECRET-settings-of-the-operator"
)

// reportingGemini is a program that answers as Gemini does and reports on stderr what it sees and what it can do. The first line of its prompt is a folder outside the plan, and the
// second is a file in the folder of the runner, which the shared folder of the runner holds and the login folder of a confined run does not.
const reportingGemini = `#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = --version ]; then echo "0.72.0"; exit 0; fi
done
read outside
read shared
echo "sandbox=${GEMINI_SANDBOX-unset}" >&2
if [ "$TMPDIR" = "$(dirname "$GEMINI_CLI_HOME")" ]; then echo "tmpdir=plan-temp" >&2; else echo "tmpdir=other:$TMPDIR" >&2; fi
echo "oauth=$(cat "$GEMINI_CLI_HOME/.gemini/oauth_creds.json" 2>/dev/null)" >&2
echo "accounts=$(cat "$GEMINI_CLI_HOME/.gemini/google_accounts.json" 2>/dev/null)" >&2
echo "settings=$(cat "$GEMINI_CLI_HOME/.gemini/settings.json" 2>/dev/null)" >&2
echo "shared=$(cat "$shared" 2>/dev/null)" >&2
if echo escaped > "$outside/escaped.txt" 2>/dev/null; then echo "outside=written" >&2; else echo "outside=refused" >&2; fi
echo '{"type":"init","session_id":"s1","model":"gemini-2.5-pro"}'
echo '{"type":"result","status":"success","stats":{"total_tokens":3,"input_tokens":2,"output_tokens":1}}'
`

// geminiRun is what one run of the reporting Gemini left: the result of the engine and the path of the file that the program tried to write outside the plan.
type geminiRun struct {
	result  agent.Result
	escaped string
}

// runGemini runs the reporting program as a Gemini step of the engine: agents.Run builds the plan, the spec and the enforcer, and the runner of the engine starts the program.
// The login folder of the runner holds the two login files and a settings file. With sandboxed set, the step has a sandbox plan and the enforcer confines the whole program.
func runGemini(t *testing.T, sandboxed bool) geminiRun {
	t.Helper()

	if _, err := gitreads.ChooseEnforcer(""); err != nil {
		t.Skip("no enforcer runs on this machine: " + err.Error())
	}

	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "gemini"), reportingGemini))

	rig := newSandboxRig(t)
	agents := &rig.f.agents
	agents.adapter = func(model.Agent) agent.Adapter { return gemini.New("/no/system/settings.json") }
	agents.runners = []model.Runner{{Name: "main", Agent: gemini.Name, ConfigDir: filepath.Join(rig.home, "login")}}
	agents.env = map[string]string{"PATH": bin + ":/usr/bin:/bin", "HOME": rig.home, "SHELL": "/bin/bash"}
	agents.run = agent.Runner{}.Run
	agents.enforcer = gitreads.ChooseEnforcer

	shared := filepath.Join(rig.home, "login", ".gemini")
	require.NoError(t, os.MkdirAll(shared, 0o700))

	for name, text := range map[string]string{"oauth_creds.json": geminiOAuthText, "google_accounts.json": geminiAccountsText, "settings.json": geminiSettingsText} {
		require.NoError(t, os.WriteFile(filepath.Join(shared, name), []byte(text), 0o600))
	}

	outside := filepath.Join(t.TempDir(), "outside")
	require.NoError(t, os.MkdirAll(outside, 0o700))

	req := request()
	req.Prompt, req.Model, req.Resume = outside+"\n"+filepath.Join(shared, "oauth_creds.json")+"\n", "gemini-2.5-pro", ""
	req.Timeout, req.IdleTimeout = time.Minute, time.Minute

	if sandboxed {
		req.Sandbox = &model.Sandbox{}
	}

	result, err := agents.Run(t.Context(), req)
	require.NoError(t, err)

	return geminiRun{result: result, escaped: filepath.Join(outside, "escaped.txt")}
}

func TestAgentRun_AGeminiStepWithASandboxPlanRunsTheWholeCliUnderTheEnforcer(t *testing.T) {
	t.Parallel()

	got := runGemini(t, true)

	require.Equal(t, agent.OutcomeExited, got.result.Outcome, "the step starts: note=%s stderr=%s", got.result.Note, got.result.Stderr)
	assert.Contains(t, got.result.Stderr, "sandbox=false\n", "the native sandbox of Gemini is off")
	assert.Contains(t, got.result.Stderr, "tmpdir=plan-temp\n", "the temporary files of the CLI go to the temporary folder of the plan, the parent of its login folder")
	assert.Contains(t, got.result.Stderr, "oauth="+geminiOAuthText+"\n", "the login file is copied into the login folder of the run")
	assert.Contains(t, got.result.Stderr, "accounts="+geminiAccountsText+"\n", "the second login file is copied too")
	assert.Contains(t, got.result.Stderr, "settings=\n", "the settings file of the operator is not copied")
	assert.Contains(t, got.result.Stderr, "shared=\n", "the folder of the runner is closed to the confined program")
	assert.Contains(t, got.result.Stderr, "outside=refused\n", "a write outside the plan is refused")
	assert.NoFileExists(t, got.escaped, "the file is absent on disk: the enforcer refused the write")
}

// TestAgentRun_AGeminiStepWithNoSandboxPlanIsNotConfined is the control of the row above: the same program and the same files, with no sandbox plan. If it fails, the row above proves nothing.
func TestAgentRun_AGeminiStepWithNoSandboxPlanIsNotConfined(t *testing.T) {
	t.Parallel()

	got := runGemini(t, false)

	require.Equal(t, agent.OutcomeExited, got.result.Outcome, "note=%s stderr=%s", got.result.Note, got.result.Stderr)
	assert.Contains(t, got.result.Stderr, "sandbox=unset\n")
	assert.Contains(t, got.result.Stderr, "settings="+geminiSettingsText+"\n", "the program reads the folder of the runner")
	assert.Contains(t, got.result.Stderr, "shared="+geminiOAuthText+"\n")
	assert.Contains(t, got.result.Stderr, "outside=written\n")
	assert.FileExists(t, got.escaped)
}
