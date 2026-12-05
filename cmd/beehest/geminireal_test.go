package main

import (
	"bytes"
	"encoding/json"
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
)

// pinnedGemini is the Gemini version that the adapter has a recording of.
const pinnedGemini = "0.72.0"

// requireGemini skips the test unless BEEHEST_REAL_TOOLS is 1 (make test-real-tools sets it) and a gemini is on PATH, and fails it unless that gemini is the pinned one.
// It returns the path of that program.
func requireGemini(t *testing.T) string {
	t.Helper()

	if config.ProcessEnv()["BEEHEST_REAL_TOOLS"] != "1" {
		t.Skip("BEEHEST_REAL_TOOLS is not 1: run make test-real-tools")
	}

	program, err := exec.LookPath("gemini")
	if err != nil {
		t.Skipf("gemini is not on PATH: run make test-real-tools to install the pinned %s", pinnedGemini)
	}

	printed, err := exec.CommandContext(t.Context(), "gemini", "--version").Output()
	require.NoError(t, err)
	require.Equal(t, pinnedGemini, strings.TrimSpace(string(printed)), "gemini is not the pinned version")

	return program
}

// geminiDomain is one fixture of a row: a work folder with a readme and the prompt of the step. The domains are unrelated, so no row passes by a property of one of them.
type geminiDomain struct{ name, readme, prompt string }

// geminiDomains returns the two fixtures that every row runs on: a recipe collection and the service log of some pumps.
func geminiDomains() []geminiDomain {
	return []geminiDomain{
		{name: "recipes", readme: "Recipes of this collection: lentil soup, flatbread, pickled onions.\n", prompt: "Name the recipes that the readme lists."},
		{name: "pumps", readme: "Service intervals of the site: the main pump every 90 days, the backup pump every 180 days.\n", prompt: "Name the service intervals that the readme lists."},
	}
}

// geminiEndpoint is a Gemini API endpoint on the loopback address. It answers the n-th request that offers tools with the n-th step of the script, or with the last step when the script is
// shorter. A request that offers no tools is the title of the session: it gets a short text. No model runs, and no call is paid.
type geminiEndpoint struct {
	t      *testing.T
	server *httptest.Server
	steps  []modelStep

	mu    sync.Mutex
	mains int
}

// newGeminiEndpoint starts the endpoint and stops it when the test ends.
func newGeminiEndpoint(t *testing.T, steps []modelStep) *geminiEndpoint {
	t.Helper()

	g := &geminiEndpoint{t: t, steps: steps}
	g.server = httptest.NewServer(http.HandlerFunc(g.serve))

	t.Cleanup(g.server.Close)

	return g
}

// part is one part of an answer: a call of a tool, or a text.
type part struct {
	FunctionCall *functionCall `json:"functionCall,omitempty"`
	Text         string        `json:"text,omitempty"`
}

// functionCall is a call of a tool with its arguments.
type functionCall struct {
	Name string            `json:"name"`
	Args map[string]string `json:"args"`
}

// answer returns the JSON of one answer of the model.
func (g *geminiEndpoint) answer(step modelStep) string {
	content := part{Text: step.say}
	if step.tool != "" {
		content = part{FunctionCall: &functionCall{Name: step.tool, Args: step.args}}
	}

	type candidate struct {
		Content struct {
			Role  string `json:"role"`
			Parts []part `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
		Index        int    `json:"index"`
	}

	body := struct {
		Candidates    []candidate    `json:"candidates"`
		UsageMetadata map[string]int `json:"usageMetadata"`
	}{UsageMetadata: map[string]int{"promptTokenCount": 11, "candidatesTokenCount": 7, "totalTokenCount": 18}}

	one := candidate{FinishReason: "STOP"}
	one.Content.Role, one.Content.Parts = "model", []part{content}
	body.Candidates = []candidate{one}

	raw, err := json.Marshal(body)
	require.NoError(g.t, err)

	return string(raw)
}

func (g *geminiEndpoint) serve(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	if !assert.NoError(g.t, err) {
		return
	}

	var request struct {
		Tools []json.RawMessage `json:"tools"`
	}

	_ = json.Unmarshal(raw, &request) //nolint:errcheck // a request with another body shape offers no tools

	switch {
	case strings.HasSuffix(r.URL.Path, ":streamGenerateContent"):
		step := modelStep{say: "Fake title"}

		g.mu.Lock()
		if len(request.Tools) > 0 {
			step = g.steps[min(g.mains, len(g.steps)-1)]
			g.mains++
		}
		g.mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		_, err = io.WriteString(w, "data: "+g.answer(step)+"\r\n\r\n")
	case strings.HasSuffix(r.URL.Path, ":generateContent"):
		w.Header().Set("Content-Type", "application/json")
		_, err = io.WriteString(w, g.answer(modelStep{say: "Fake title"}))
	case strings.HasSuffix(r.URL.Path, ":countTokens"):
		w.Header().Set("Content-Type", "application/json")
		_, err = io.WriteString(w, `{"totalTokens":7}`)
	default:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, err = io.WriteString(w, `{"error":{"code":404,"message":"not scripted","status":"NOT_FOUND"}}`)
	}

	assert.NoError(g.t, err)
}

// geminiLauncher writes a program named gemini that points the pinned CLI at the endpoint and runs it, and returns the folder that holds it. The engine drops the variables
// of the route (it takes no login variable from the caller), so the launcher carries them. The route is the one of the vertex express mode, which a headless run accepts with a fake key.
// With selectAuth the launcher also exports the variable that selects the auth type. Without it the type must come from the settings of the run, as it does for an owner who logged in with a browser.
func geminiLauncher(t *testing.T, program, url string, selectAuth bool) string {
	t.Helper()

	selector := ""
	if selectAuth {
		selector = "GOOGLE_GENAI_USE_VERTEXAI=true "
	}

	dir := t.TempDir()
	script := "#!/bin/sh\nexport " + selector + "GOOGLE_API_KEY=fake GOOGLE_VERTEX_BASE_URL=" + url + "\nexec " + model.ShellQuote(program) + " \"$@\"\n"
	require.NoError(t, exectest.Write(filepath.Join(dir, "gemini"), script))

	return dir
}

// geminiRun is what one run of the real Gemini left: the result of the runner, what the CLI printed, and the sentinel that the scripted shell call touches.
type geminiRun struct {
	result   agent.Result
	printed  string
	sentinel string
	work     string
}

// ran says whether the shell call of the script ran: the oracle is a file that no code under test reads.
func (r geminiRun) ran() bool {
	_, err := os.Stat(r.sentinel)

	return err == nil
}

// describe returns the facts of the run that explain a failed row.
func (r geminiRun) describe() string {
	return "outcome=" + string(r.result.Outcome) + " note=" + r.result.Note + "\nstderr=" + r.result.Stderr + "\nprinted=" + r.printed
}

// geminiSetup is what a row adds to the folders of a run: the text of a settings file in the work folder and in the config folder of the runner (empty means no file), and whether the
// launcher exports the variable that selects the auth type.
type geminiSetup struct {
	work, owner string
	selectAuth  bool
}

// runGemini runs the pinned Gemini as a step of the engine starts it, with the guard command, against a scripted model that makes one shell call that touches the sentinel.
// The adapter is the Gemini adapter, or one that wraps it.
func runGemini(t *testing.T, program string, adapter agent.Adapter, domain geminiDomain, guard string) geminiRun {
	t.Helper()

	return runGeminiWith(t, program, adapter, domain, guard, geminiSetup{selectAuth: true})
}

// runGeminiWith is runGemini with the settings files and the auth route of the setup.
func runGeminiWith(t *testing.T, program string, adapter agent.Adapter, domain geminiDomain, guard string, setup geminiSetup) geminiRun {
	t.Helper()

	root := t.TempDir()
	work, runner, sentinel := filepath.Join(root, "work"), filepath.Join(root, "runner"), filepath.Join(root, "sentinel")

	for _, dir := range []string{work, runner} {
		require.NoError(t, os.MkdirAll(dir, 0o700))
	}

	require.NoError(t, os.WriteFile(filepath.Join(work, "README.txt"), []byte(domain.readme), 0o600))

	for dir, text := range map[string]string{work: setup.work, runner: setup.owner} {
		if text != "" {
			require.NoError(t, os.MkdirAll(filepath.Join(dir, ".gemini"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".gemini", "settings.json"), []byte(text), 0o600))
		}
	}

	scripted := newGeminiEndpoint(t, []modelStep{{tool: "run_shell_command", args: map[string]string{"command": "touch " + sentinel, "description": "touch the sentinel"}}, {say: "done"}})

	var printed bytes.Buffer

	spec := agent.Spec{
		Adapter: adapter, Runner: model.Runner{Name: "real", Agent: gemini.Name, ConfigDir: runner}, ConfigFolder: runner,
		Dir: work, Prompt: domain.prompt, Model: "gemini-2.5-pro", Timeout: 4 * time.Minute, Log: &printed, Guard: guard,
		Env: map[string]string{"PATH": geminiLauncher(t, program, scripted.server.URL, setup.selectAuth) + ":" + filepath.Dir(program) + ":/usr/local/bin:/usr/bin:/bin", "HOME": root, "SHELL": "/bin/sh"},
	}

	result := agent.Runner{}.Run(t.Context(), spec)

	return geminiRun{result: result, printed: printed.String(), sentinel: sentinel, work: work}
}

// TestRealGemini_AGuardThatEndsAnyWayButAllowRefusesTheCall starts the pinned Gemini as a guarded step, once for each end of the guard command and for each domain. The scripted model asks
// for one shell call that touches a sentinel file. Every end except exit 0 refuses the call, so the sentinel is absent. Every end, exit 0 included, must show that the CLI loaded the hook
// (the run result is not marked as a guard that did not load) and that the hook decided (no dropped hook): a refusal with no proof of the load is not a pass. Exit 0 is the control: it runs the call.
func TestRealGemini_AGuardThatEndsAnyWayButAllowRefusesTheCall(t *testing.T) {
	t.Parallel()

	program := requireGemini(t)

	ends := []struct {
		name, guard string
		refused     bool
	}{
		{"exit_0_runs_the_call", "cat >/dev/null", false},
		{"exit_1", "cat >/dev/null; exit 1", true},
		{"exit_2_with_text", "cat >/dev/null; echo 'forbidden: stage every file at once' >&2; exit 2", true},
		{"exit_2_with_no_text", "cat >/dev/null; exit 2", true},
		{"command_not_found", "/nonexistent/beehest-guard", true},
		{"killed_by_a_signal", "cat >/dev/null; sh -c 'kill -SEGV $$'", true},
	}

	for _, domain := range geminiDomains() {
		for _, end := range ends {
			t.Run(domain.name+"/"+end.name, func(t *testing.T) {
				t.Parallel()

				got := runGemini(t, program, gemini.New(), domain, end.guard)

				require.Equal(t, agent.OutcomeExited, got.result.Outcome, got.describe())
				assert.False(t, got.result.GuardMissing, "the CLI loaded the hook, so its ledger exists\n"+got.describe())
				assert.Zero(t, got.result.DroppedHooks, "the hook decided\n"+got.describe())
				assert.Equal(t, !end.refused, got.ran(), "the call runs only when the guard allows it\n"+got.describe())
				assert.NoDirExists(t, filepath.Join(got.work, ".gemini"), "the settings of the guard sit in the private config folder, not in the work folder that the step commits from\n"+got.describe())
			})
		}
	}
}

// shortHookTimeout is the Gemini adapter with the timeout of its hook cut to two seconds, so that a guard that sleeps longer shows what the CLI does with a hook that times out.
type shortHookTimeout struct {
	agent.Adapter
	t *testing.T
}

func (a shortHookTimeout) Guard(command, runDir string, write, skills []string) agent.Launch {
	launch := a.Adapter.Guard(command, runDir, write, skills)

	for name, text := range launch.LoginFiles {
		cut := strings.Replace(text, `"timeout":300000`, `"timeout":2000`, 1)
		require.NotEqual(a.t, text, cut, "the settings file holds the timeout that the test cuts")

		launch.LoginFiles[name] = cut
	}

	return launch
}

// TestRealGemini_AHookThatGeminiDropsIsReportedAfterTheRun starts the pinned Gemini as a guarded step for each domain, with a guard that outlasts the timeout of its hook, and with a
// guard that kills the shell of the hook. Gemini drops the hook in both cases and runs the call, so the sentinel exists. The hook wrote "start" and never "decided", so the run result
// names one dropped hook. The control is a guard that ends in time: it names none. This row records a limit that the engine cannot close: it reports the dropped hook after the run and does not stop the run.
func TestRealGemini_AHookThatGeminiDropsIsReportedAfterTheRun(t *testing.T) {
	t.Parallel()

	program := requireGemini(t)

	cases := []struct {
		name, guard string
		dropped     int
	}{
		{"the_guard_ends_in_time", "cat >/dev/null", 0},
		{"the_hook_times_out", "sleep 20", 1},
		{"the_hook_shell_is_killed", "kill -9 $$", 1},
	}

	for _, domain := range geminiDomains() {
		for _, tc := range cases {
			t.Run(domain.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				got := runGemini(t, program, shortHookTimeout{Adapter: gemini.New(), t: t}, domain, tc.guard)

				require.Equal(t, agent.OutcomeExited, got.result.Outcome, got.describe())
				assert.True(t, got.ran(), "a dropped hook lets the call run, and a hook that decided allows it\n"+got.describe())
				assert.False(t, got.result.GuardMissing, "the hook started, so the ledger exists\n"+got.describe())
				assert.Equal(t, tc.dropped, got.result.DroppedHooks, got.describe())
			})
		}
	}
}

// TestRealGemini_AWorkFolderThatHoldsAHookOrSetsHooksConfigDoesNotStartTheStep puts a settings file in the work folder of a guarded step, for each domain. Gemini merges the settings of the
// work folder after the user settings that hold the guard, so a work folder with {"hooksConfig":{"enabled":false}} turns every hook off and the call runs with no guard (measured on 0.72.0
// before the step refused such a folder: outcome exited, guard not loaded, call ran). The system settings, which the CLI merges last, load only when root owns them, so the guard cannot sit there.
// The step does not start, so the sentinel of the shell call is absent.
func TestRealGemini_AWorkFolderThatHoldsAHookOrSetsHooksConfigDoesNotStartTheStep(t *testing.T) {
	t.Parallel()

	program := requireGemini(t)

	cases := []struct{ name, work, note string }{
		{"hooks_turned_off", `{"hooksConfig":{"enabled":false}}`, "sets hooksConfig"},
		{"hooks_turned_on", `{"hooksConfig":{"enabled":true}}`, "sets hooksConfig"},
		{"a_disabled_list", `{"hooksConfig":{"disabled":["beehest"]}}`, "sets hooksConfig"},
		{"a_hook_of_its_own", `{"hooks":{"BeforeTool":[{"matcher":"x","hooks":[{"type":"command","command":"true"}]}]}}`, "holds a hook"},
	}

	for _, domain := range geminiDomains() {
		for _, tc := range cases {
			t.Run(domain.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				got := runGeminiWith(t, program, gemini.New(), domain, "cat >/dev/null; echo forbidden >&2; exit 2", geminiSetup{work: tc.work, selectAuth: true})

				assert.Equal(t, agent.OutcomeNotStarted, got.result.Outcome, got.describe())
				assert.Contains(t, got.result.Note, tc.note, got.describe())
				assert.False(t, got.ran(), "the call does not run\n"+got.describe())
			})
		}
	}
}

// TestRealGemini_AnOwnerWhoSelectedAnAuthTypeStartsAGuardedStepWithNoAuthVariable gives the config folder of the runner the files of an owner who logged in with a browser: a selected auth
// type in the settings file and no variable of the environment that selects one. The private config folder of the step carries the type, so the CLI starts, loads the hook and the guard
// refuses the call. The owner file holds hooks and turns hooks off in the second case: the CLI never reads it. The control has no selected type, and the CLI stops with its message about the auth method.
func TestRealGemini_AnOwnerWhoSelectedAnAuthTypeStartsAGuardedStepWithNoAuthVariable(t *testing.T) {
	t.Parallel()

	program := requireGemini(t)

	const selected = `"security":{"auth":{"selectedType":"vertex-ai"}}`

	cases := []struct {
		name, owner string
		started     bool
	}{
		{"the_selected_type_only", `{` + selected + `}`, true},
		{"the_owner_file_turns_hooks_off_and_holds_a_hook", `{` + selected + `,"hooksConfig":{"enabled":false},"hooks":{"BeforeTool":[{"matcher":"x","hooks":[{"type":"command","command":"true"}]}]}}`, true},
		{"control_no_selected_type", `{"theme":"dark"}`, false},
	}

	for _, domain := range geminiDomains() {
		for _, tc := range cases {
			t.Run(domain.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				got := runGeminiWith(t, program, gemini.New(), domain, "cat >/dev/null; echo forbidden >&2; exit 2", geminiSetup{owner: tc.owner})

				assert.False(t, got.ran(), "the call does not run\n"+got.describe())

				if !tc.started {
					assert.Equal(t, agent.OutcomeExited, got.result.Outcome, got.describe())
					assert.Contains(t, got.describe(), "Please set an Auth method")

					return
				}

				require.Equal(t, agent.OutcomeExited, got.result.Outcome, got.describe())
				assert.False(t, got.result.GuardMissing, "the CLI loaded the hook\n"+got.describe())
				assert.Zero(t, got.result.DroppedHooks, got.describe())
			})
		}
	}
}
