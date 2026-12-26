package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

// pinnedGemini is the Gemini version that scripts/real-tools installs.
const pinnedGemini = "0.72.0"

// geminiModel is a stand-in for the Gemini API on the loopback address. It answers each request with the same text and keeps every request body.
type geminiModel struct {
	server *httptest.Server

	mu       sync.Mutex
	requests strings.Builder
}

func newGeminiModel(t *testing.T) *geminiModel {
	t.Helper()

	const reply = `{"candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP","index":0}],` +
		`"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1,"totalTokenCount":2}}`

	m := &geminiModel{}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}

		m.mu.Lock()
		m.requests.Write(raw)
		m.requests.WriteByte('\n')
		m.mu.Unlock()

		kind, body := "application/json", reply
		if strings.Contains(r.URL.Path, "streamGenerateContent") {
			kind, body = "text/event-stream", "data: "+reply+"\n\n"
		}

		w.Header().Set("Content-Type", kind)
		_, err = io.WriteString(w, body)
		assert.NoError(t, err)
	}))
	t.Cleanup(m.server.Close)

	return m
}

func (m *geminiModel) seen() string {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.requests.String()
}

// requireGemini skips the test unless BEEHEST_REAL_TOOLS is 1, fails it unless the gemini on PATH is the pinned one, and returns its path.
func requireGemini(t *testing.T) string {
	t.Helper()

	if config.ProcessEnv()["BEEHEST_REAL_TOOLS"] != "1" {
		t.Skip("BEEHEST_REAL_TOOLS is not 1: run make test-real-tools")
	}

	program, err := exec.LookPath("gemini")
	require.NoError(t, err, "gemini is missing from PATH: run make test-real-tools to install the pinned %s", pinnedGemini)

	printed, err := exec.CommandContext(t.Context(), program, "--version").Output() //nolint:gosec // G204: the gemini that make test-real-tools installs
	require.NoError(t, err)
	require.Equal(t, pinnedGemini, strings.TrimSpace(string(printed)), "gemini is not the pinned version")

	return program
}

// runRealGemini runs one sandboxed step of the pinned Gemini as the engine runs it, against the stand-in model. The settings of the runner name the login method with a key,
// and hold a hook that must not reach the run. A program of the test gives the CLI the made-up key and the address of the stand-in, then starts the real CLI.
func runRealGemini(t *testing.T, subagents bool) (agent.Result, string) {
	t.Helper()

	program := requireGemini(t)

	node, err := exec.LookPath("node")
	require.NoError(t, err)

	target, err := filepath.EvalSymlinks(program)
	require.NoError(t, err)

	stand := newGeminiModel(t)
	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "gemini"),
		"#!/bin/sh\nexport GEMINI_API_KEY=made-up GOOGLE_GEMINI_BASE_URL="+stand.server.URL+"\nexec \""+program+"\" \"$@\"\n"))

	rig := newSandboxRig(t)
	agents := &rig.f.agents
	projects := repositoryProject()
	project := projects["p"]
	// The install folders of the CLI and of node, which are not system folders on every machine.
	project.SandboxRead = []string{filepath.Dir(program), filepath.Dir(filepath.Dir(target)), filepath.Dir(filepath.Dir(node))}
	projects["p"] = project
	agents.projects = projects
	agents.adapter = func(model.Agent) agent.Adapter { return gemini.New(filepath.Join(rig.home, "no-policies")) }
	agents.runners = []model.Runner{{Name: "main", Agent: gemini.Name, ConfigDir: filepath.Join(rig.home, "login")}}
	agents.env = map[string]string{"PATH": bin + ":" + filepath.Dir(node) + ":/usr/bin:/bin", "HOME": rig.home, "SHELL": "/bin/bash"}
	agents.run = agent.Runner{}.Run
	agents.enforcer = gitreads.ChooseEnforcer

	settings := filepath.Join(rig.home, "login", ".gemini", "settings.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(settings), 0o700))
	require.NoError(t, os.WriteFile(settings, []byte(`{"security":{"auth":{"selectedType":"gemini-api-key"}}}`), 0o600))

	req := request()
	req.Prompt, req.Model, req.Resume = "Say done.", "gemini-2.5-pro", ""
	req.Timeout, req.IdleTimeout = 4*time.Minute, 4*time.Minute
	req.Sandbox = &model.Sandbox{Network: []string{"127.0.0.1"}}
	req.Subagents = subagents

	result, err := agents.Run(t.Context(), req)
	require.NoError(t, err)

	return result, stand.seen()
}

func TestRealGemini_ASandboxedStepStartsAndTheModelIsOfferedNoSubagentTool(t *testing.T) {
	t.Parallel()

	result, requests := runRealGemini(t, false)

	require.Equal(t, agent.OutcomeExited, result.Outcome, "note=%s stderr=%s", result.Note, result.Stderr)
	require.Equal(t, 0, result.ExitCode, "stderr=%s", result.Stderr)
	assert.Contains(t, requests, "functionDeclarations", "the model was asked, with tools")
	assert.NotContains(t, requests, `"name":"invoke_agent"`)
}

// TestRealGemini_AStepWithSubagentsOnIsOfferedTheSubagentTool is the control of the row above.
func TestRealGemini_AStepWithSubagentsOnIsOfferedTheSubagentTool(t *testing.T) {
	t.Parallel()

	result, requests := runRealGemini(t, true)

	require.Equal(t, 0, result.ExitCode, "note=%s stderr=%s", result.Note, result.Stderr)
	assert.Contains(t, requests, `"name":"invoke_agent"`)
}
