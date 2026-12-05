package opencode_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/opencode"
)

// closedEnv is what a sandboxed run sets so that no file of the owner or of the checkout changes the run.
func closedEnv(runDir string) map[string]string {
	return map[string]string{
		"OPENCODE_CONFIG_DIR":              filepath.Join(runDir, "config"),
		"XDG_CONFIG_HOME":                  filepath.Join(runDir, "xdg"),
		"OPENCODE_DISABLE_PROJECT_CONFIG":  "1",
		"OPENCODE_DISABLE_CLAUDE_CODE":     "1",
		"OPENCODE_DISABLE_EXTERNAL_SKILLS": "1",
		"OPENCODE_DISABLE_AUTOUPDATE":      "1",
		"OPENCODE_DISABLE_MODELS_FETCH":    "1",
		"OPENCODE_DISABLE_LSP_DOWNLOAD":    "1",
	}
}

func TestPlain_WithNoOutputFileAddsNothing(t *testing.T) {
	t.Parallel()

	assert.Equal(t, agent.Launch{}, opencode.New().Plain("/run", nil, nil))
}

func TestSandbox_ClosesTheRunAndMovesTheCacheAndStateIntoTheTemporaryFolder(t *testing.T) {
	t.Parallel()

	launch := opencode.New().Sandbox(agent.SandboxPlan{Work: "/w", Temp: "/tmp/box"}, "/run", nil, nil)

	env := closedEnv("/run")
	env["XDG_CONFIG_HOME"] = filepath.Join("/tmp/box", "login")
	env["TMPDIR"] = "/tmp/box"
	env["XDG_CACHE_HOME"] = filepath.Join("/tmp/box", "cache")
	env["XDG_STATE_HOME"] = filepath.Join("/tmp/box", "state")

	assert.Equal(t, env, launch.Env)
	assert.Empty(t, launch.Files)
	assert.Empty(t, launch.Args)
	assert.NotContains(t, launch.Env, "OPENCODE_PURE")
}

func TestLaunch_OpensTheFolderOfEachOutputFileThroughTheInlineConfigInEveryMode(t *testing.T) {
	t.Parallel()

	const want = `{"permission":{"external_directory":{"/state/outputs/7.review/*":"allow"}}}`

	adapter := opencode.New()
	write := []string{"/state/outputs/7.review/output.json"}

	assert.JSONEq(t, want, adapter.Sandbox(agent.SandboxPlan{Work: "/w"}, "/run", write, nil).Env["OPENCODE_CONFIG_CONTENT"], "sandbox")

	open := adapter.Plain("/run", write, nil)
	assert.JSONEq(t, want, open.Env["OPENCODE_CONFIG_CONTENT"], "no sandbox")
	assert.NotContains(t, open.Env, "OPENCODE_CONFIG_DIR", "a run with no sandbox stays open: only the output folder is added")
	assert.Empty(t, open.Files)
	assert.NotContains(t, open.Env, "OPENCODE_PERMISSION", "the variable of a step with no edits is not replaced")
}
