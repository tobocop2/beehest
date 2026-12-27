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

// geminiStep is one step of the real Gemini. The zero value is a sandboxed step with subagents off and no skill.
type geminiStep struct {
	// plain runs the step with no sandbox, in a work folder that the machine trusts.
	plain     bool
	subagents bool
	// workSkill is the text of a skill file of the work folder, for a step that declares the skill review. Empty means a step with no skill.
	workSkill string
	// server is true for a runner that names the stand-in as its model server, and settings is then the settings file of the runner, "" for none.
	server   bool
	settings string
}

const (
	workSkillFile = ".gemini/skills/x/SKILL.md"
	declaredText  = "the declared skill of the test"
	workText      = "the work skill of the test"
)

// putFile writes a file below dir with its folders.
func putFile(t *testing.T, dir, name, text string) {
	t.Helper()

	path := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

// runRealGemini runs one step of the pinned Gemini as the engine runs it, against the stand-in model, and returns the requests that the model got. The settings of
// the runner name the login method with a key. A program of the test gives the CLI the made-up key and the address of the stand-in, then starts the real CLI.
func runRealGemini(t *testing.T, step geminiStep) (agent.Result, string) {
	t.Helper()

	program := requireGemini(t)

	node, err := exec.LookPath("node")
	require.NoError(t, err)

	target, err := filepath.EvalSymlinks(program)
	require.NoError(t, err)

	trust := ""
	if step.plain {
		trust = "GEMINI_CLI_TRUST_WORKSPACE=true "
	}

	stand := newGeminiModel(t)
	bin := t.TempDir()

	variables := "export " + trust + "GEMINI_API_KEY=made-up GOOGLE_GEMINI_BASE_URL=" + stand.server.URL + "\n"
	if step.server {
		// The runner of the step names the server, so beehest gives the CLI its variables.
		variables = "export " + trust + "BEEHEST_REAL_ROW=server\n"
	}

	require.NoError(t, exectest.Write(filepath.Join(bin, "gemini"), "#!/bin/sh\n"+variables+"exec \""+program+"\" \"$@\"\n"))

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

	settings := `{"security":{"auth":{"selectedType":"gemini-api-key"}}}`
	if step.server {
		agents.runners[0].BaseURL = stand.server.URL
		settings = step.settings
		require.NoError(t, os.MkdirAll(filepath.Join(rig.home, "login"), 0o700))
	}

	if settings != "" {
		putFile(t, filepath.Join(rig.home, "login"), ".gemini/settings.json", settings)
	}

	req := request()
	req.Prompt, req.Model, req.Resume = "Say done.", "gemini-2.5-pro", ""
	req.Timeout, req.IdleTimeout = 4*time.Minute, 4*time.Minute
	req.Subagents = step.subagents

	switch {
	case step.plain:
	case step.server:
		req.Sandbox = &model.Sandbox{}
	default:
		req.Sandbox = &model.Sandbox{Network: []string{"127.0.0.1"}}
	}

	if step.workSkill != "" {
		req.Skills = []string{"review"}
		putFile(t, filepath.Join(rig.home, "login"), ".gemini/skills/review/SKILL.md", "---\nname: review\ndescription: "+declaredText+"\n---\nbody\n")
		putFile(t, rig.work, workSkillFile, step.workSkill)
	}

	result, err := agents.Run(t.Context(), req)
	require.NoError(t, err)

	return result, stand.seen()
}

func TestRealGemini_ASandboxedStepStartsAndTheModelIsOfferedNoSubagentTool(t *testing.T) {
	t.Parallel()

	result, requests := runRealGemini(t, geminiStep{})

	require.Equal(t, agent.OutcomeExited, result.Outcome, "note=%s stderr=%s", result.Note, result.Stderr)
	require.Equal(t, 0, result.ExitCode, "stderr=%s", result.Stderr)
	assert.Contains(t, requests, "functionDeclarations", "the model was asked, with tools")
	assert.NotContains(t, requests, `"name":"invoke_agent"`)
}

// TestRealGemini_AStepWithSubagentsOnIsOfferedTheSubagentTool is the control of the row above.
func TestRealGemini_AStepWithSubagentsOnIsOfferedTheSubagentTool(t *testing.T) {
	t.Parallel()

	result, requests := runRealGemini(t, geminiStep{subagents: true})

	require.Equal(t, 0, result.ExitCode, "note=%s stderr=%s", result.Note, result.Stderr)
	assert.Contains(t, requests, `"name":"invoke_agent"`)
}

// inBothModes runs check for each skill text in a step with a sandbox and in one with none.
func inBothModes(t *testing.T, texts map[string]string, check func(t *testing.T, result agent.Result, requests string)) {
	t.Helper()

	for name, text := range texts {
		for mode, plain := range map[string]bool{"sandbox": false, "no sandbox": true} {
			t.Run(name+", "+mode, func(t *testing.T) {
				t.Parallel()

				result, requests := runRealGemini(t, geminiStep{plain: plain, workSkill: text})
				check(t, result, requests)
			})
		}
	}
}

func TestRealGemini_AWorkSkillWithAPlainHeadIsOfferedBesideTheDeclaredSkill(t *testing.T) {
	t.Parallel()

	inBothModes(t, map[string]string{
		"a plain name":         "---\nname: other\ndescription: " + workText + "\n---\nbody\n",
		"line ends of windows": "---\r\nname: other\r\ndescription: " + workText + "\r\n---\r\nbody\r\n",
		"accents":              "---\nname: révision\ndescription: " + workText + " vérifie les règles\n---\n",
		"japanese":             "---\nname: レビュー\ndescription: " + workText + " 変更を確認します\n---\n",
		"emoji":                "---\nname: ship it\ndescription: " + workText + " \U0001F680 \u2764\uFE0F\n---\n",
		"a folded description": "---\nname: other\ndescription: >-\n  " + workText + " Use it when\n  a change: is ready.\nmetadata:\n  version: \"1.0\"\n---\n",
	}, func(t *testing.T, result agent.Result, requests string) {
		t.Helper()

		require.Equal(t, agent.OutcomeExited, result.Outcome, "note=%s stderr=%s", result.Note, result.Stderr)
		assert.Contains(t, requests, declaredText)
		assert.Contains(t, requests, workText)
	})
}

func TestRealGemini_AStepWithADeclaredSkillDoesNotStartBesideAWorkSkillWithTheSameNameOrNoPlainHead(t *testing.T) {
	t.Parallel()

	const end = "\ndescription: " + workText + "\n---\nbody\n"

	inBothModes(t, map[string]string{
		"the same name":                "---\nname: review" + end,
		"another case":                 "---\nname: Review" + end,
		"a name in quotes":             "---\n\"name\": \"review\"" + end,
		"a name that goes on":          "---\nname: \"rev\\\n\n  iew\"" + end,
		"a space after the first line": "--- \nname: review" + end,
		"a byte order mark":            "\uFEFF---\nname: review" + end,
		"two byte order marks":         "\uFEFF\uFEFF---\nname: review" + end,
		"a tab line first":             "---\n\t\na: 1\rname: review" + end,
		"a byte that is no UTF-8":      "---\nz: \xff\ra: 1\rname: review" + end,
		"a merge key":                  "---\nb: &b\n  \"name\": review\n? !!merge\n: *b" + end,
		"a list as the key":            "---\n[name]: review" + end,
		"a line separator":             "---\na: 1 # c\u2028b: '\n\"name\": review\ndescription: " + workText + "\n# '\n---",
		"a byte order mark in a name":  "---\nname: \uFEFFreview\ndescription: " + workText + "\n...\nx: 1\n---",
		"a second name line":           "---\nname: other\nx: [\nname: review" + end,
	}, func(t *testing.T, result agent.Result, requests string) {
		t.Helper()

		assert.Equal(t, agent.OutcomeNotStarted, result.Outcome)
		assert.Contains(t, result.Note, workSkillFile)
		assert.Contains(t, result.Note, `the line "name: my-skill"`)
		assert.Empty(t, requests, "the model was not asked")
	})
}

func TestRealGemini_AStepWithNoSandboxDoesNotStartOnAModelServer(t *testing.T) {
	t.Parallel()

	result, requests := runRealGemini(t, geminiStep{plain: true, server: true, settings: `{"security":{"auth":{"selectedType":"gemini-api-key"}}}`})

	assert.Equal(t, agent.OutcomeNotStarted, result.Outcome, "stderr=%s", result.Stderr)
	assert.Contains(t, result.Note, "needs the sandbox")
	assert.Empty(t, requests)
}

func TestRealGemini_AModelServerIsCalledWithEachSettingsFileInASandbox(t *testing.T) {
	t.Parallel()

	for name, settings := range map[string]string{
		"no settings file": "",
		"no method":        `{}`,
		"a Google sign-in": `{"security":{"auth":{"selectedType":"oauth-personal"}}}`,
		"no JSON":          `{not json`,
		"the key method":   `{"security":{"auth":{"selectedType":"gemini-api-key"}}}`,
		"a comment":        "// note\n" + `{"security":{"auth":{"selectedType":"gemini-api-key"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result, requests := runRealGemini(t, geminiStep{server: true, settings: settings})

			require.Equal(t, agent.OutcomeExited, result.Outcome, "note=%s stderr=%s", result.Note, result.Stderr)
			assert.Equal(t, 0, result.ExitCode, "stderr=%s", result.Stderr)
			assert.NotEmpty(t, requests, "the CLI called the server of the runner")
		})
	}
}
