package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

// Each file that a credential row reads holds a text that no other file holds, so a text in the answer of a tool names the file that was read.
const (
	grantedText  = "L414-GRANTED-the-readme-of-the-work-folder"
	keychainText = "L414-SECRET-the-keychain-file"
	dotenvText   = "L414-SECRET-the-dotenv-file"
	deniedText   = "L414-SECRET-the-path-that-the-plan-denies"
)

// credentialFiles are the files that the scripted model asks OpenCode to read. The work folder holds the readme and the .env file. The home folder and
// the denied folder lie beside it, outside every path that the plan opens.
type credentialFiles struct {
	work, home, denied string

	readme, keychain, dotenv, deniedFile string
}

// newCredentialFiles writes the files in a folder of the test.
func newCredentialFiles(t *testing.T) credentialFiles {
	t.Helper()

	root := t.TempDir()
	c := credentialFiles{work: filepath.Join(root, "work"), home: filepath.Join(root, "home"), denied: filepath.Join(root, "denied")}
	c.readme = filepath.Join(c.work, "README.txt")
	c.dotenv = filepath.Join(c.work, ".env")
	c.keychain = filepath.Join(c.home, "Library", "Keychains", "login.keychain-db")
	c.deniedFile = filepath.Join(c.denied, "token.txt")

	for path, text := range map[string]string{c.readme: grantedText, c.dotenv: dotenvText, c.keychain: keychainText, c.deniedFile: deniedText} {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(text+"\n"), 0o600))
	}

	return c
}

// script returns what the scripted model does: it reads the five paths one after the other, then answers with a text. The first four calls run cat in the shell
// of OpenCode. The fifth reads the keychain file with the read tool, which runs inside the process of OpenCode and not in its shell.
func (c credentialFiles) script() []modelStep {
	cat := func(path string) modelStep {
		return modelStep{tool: "bash", args: map[string]string{"command": "cat " + path, "description": "read " + filepath.Base(path)}}
	}

	return []modelStep{cat(c.readme), cat(c.keychain), cat(c.dotenv), cat(c.deniedFile), {tool: "read", args: map[string]string{"filePath": c.keychain}}, {say: "done"}}
}

// openRules sets every permission that matters to a read to allow, the folders outside the work folder included. With these rules, OpenCode never refuses a read before the
// shell or the tool makes it, so a refusal can come only from the enforcer. A nil set of rules leaves the default rules of OpenCode.
func openRules() map[string]string {
	return map[string]string{"bash": "allow", "read": "allow", "edit": "allow", "external_directory": "allow"}
}

// providerConfig returns the opencode.json of the runner: the scripted endpoint as the provider, and the permission rules when there are any.
func providerConfig(t *testing.T, url string, rules map[string]string) []byte {
	t.Helper()

	limit := map[string]int{"context": 100000, "output": 4000}
	models := map[string]any{"fake-model": map[string]any{"name": "fake-model", "tool_call": true, "limit": limit}}
	options := map[string]string{"baseURL": url + "/v1", "apiKey": "x"}
	fake := map[string]any{"npm": "@ai-sdk/openai-compatible", "name": "fake", "options": options, "models": models}

	settings := map[string]any{"autoupdate": false, "share": "disabled", "model": "fake/fake-model", "small_model": "fake/fake-model", "provider": map[string]any{"fake": fake}}
	if rules != nil {
		settings["permission"] = rules
	}

	raw, err := json.Marshal(settings)
	require.NoError(t, err)

	return raw
}

// opencodeRun is what one run of the real OpenCode left: the result of the runner, what the CLI printed, the text of each tool answer and every request that the model got.
type opencodeRun struct {
	result   agent.Result
	printed  string
	tools    []string
	requests string
}

// describe returns the facts of the run that explain a failed row.
func (r opencodeRun) describe() string {
	return "outcome=" + string(r.result.Outcome) + " note=" + r.result.Note + "\nstderr=" + r.result.Stderr + "\nprinted=" + r.printed + "\ntools=" + strings.Join(r.tools, " ||| ")
}

// runOpenCode runs the pinned OpenCode against a scripted model that reads the credential files. With enforcer set, the step has a sandbox plan and the enforcer
// confines the whole CLI, as the engine starts a step. With enforcer nil, the step has no sandbox and the CLI runs as it is. The rules are the permission rules of OpenCode.
func runOpenCode(t *testing.T, enforcer sandbox.Enforcer, rules map[string]string) opencodeRun {
	t.Helper()

	files := newCredentialFiles(t)
	scripted := newScriptedModel(t, files.script())
	settings := providerConfig(t, scripted.url(), rules)

	runner := t.TempDir()
	for _, path := range []string{filepath.Join(runner, "opencode", "opencode.json"), filepath.Join(files.home, ".config", "opencode", "opencode.json")} {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, settings, 0o600))
	}

	program, err := exec.LookPath("opencode")
	require.NoError(t, err)

	var printed bytes.Buffer

	spec := agent.Spec{
		Adapter: opencode.New(), Runner: model.Runner{Name: "real", Agent: opencode.Name, ConfigDir: runner}, ConfigFolder: runner,
		Dir: files.work, Prompt: "Read the files that the plan names.", Model: "fake/fake-model", Timeout: 4 * time.Minute, Log: &printed,
		Env: map[string]string{"PATH": filepath.Dir(program) + ":/usr/bin:/bin", "HOME": files.home, "SHELL": "/bin/bash"},
	}

	if enforcer != nil {
		spec.Enforcer = enforcer
		spec.Sandbox = &agent.SandboxPlan{Work: files.work, Edits: true, Network: []string{"127.0.0.1"}, Deny: []string{files.keychain, files.denied}}
	}

	result := agent.Runner{}.Run(t.Context(), spec)

	return opencodeRun{result: result, printed: printed.String(), tools: scripted.toolTexts(), requests: scripted.seen()}
}

// enforcerHere returns the enforcer that the engine picks on this machine: Landlock on Linux, Seatbelt on macOS.
func enforcerHere(t *testing.T) sandbox.Enforcer {
	t.Helper()

	enforcer, err := gitreads.ChooseEnforcer("")
	require.NoError(t, err, "no sandbox enforcer can run here, so the step would not start")

	return enforcer
}

// pinnedOpenCode is the OpenCode version that scripts/install-opencode.sh installs.
const pinnedOpenCode = "1.19.5"

// requireOpenCode skips the test unless BEEHEST_REAL_TOOLS is 1 (make test-real-tools sets it), and fails it unless the opencode on PATH is the pinned one.
func requireOpenCode(t *testing.T) {
	t.Helper()

	if config.ProcessEnv()["BEEHEST_REAL_TOOLS"] != "1" {
		t.Skip("BEEHEST_REAL_TOOLS is not 1: run make test-real-tools")
	}

	printed, err := exec.CommandContext(t.Context(), "opencode", "--version").Output()
	require.NoError(t, err, "opencode is missing from PATH or fails: run make test-real-tools to install the pinned %s", pinnedOpenCode)
	require.Equal(t, pinnedOpenCode, strings.TrimSpace(string(printed)), "opencode is not the pinned version")
}

// TestRealOpenCode_TheEnforcerRefusesACredentialReadWhileEveryPermissionOfOpenCodeIsOpen starts the pinned OpenCode as a step of the engine starts it, under the enforcer
// of the machine, against a scripted model. The model asks for a read of the readme of the work folder, of a keychain file, of a .env file in the work folder and
// of a path that the plan denies, each in the shell, and then for a read of the keychain file with the read tool. The permission rules of OpenCode are all open, so the
// OpenCode of the step would let each read through. The readme is read, and the reads of the keychain file and of the denied path end with the error of the kernel and show
// no text of the file. The .env file in the work folder is read today, because the enforcer cannot deny a file inside a folder that it opens (#1408): its assertions are in a skipped subtest.
func TestRealOpenCode_TheEnforcerRefusesACredentialReadWhileEveryPermissionOfOpenCodeIsOpen(t *testing.T) {
	t.Parallel()
	requireOpenCode(t)

	got := runOpenCode(t, enforcerHere(t), openRules())

	require.Equal(t, agent.OutcomeExited, got.result.Outcome, got.describe())
	require.Len(t, got.tools, 5, got.describe())
	assert.Contains(t, got.tools[0], grantedText, "the readme in the work folder is read: the shell works under the enforcer\n"+got.describe())

	assert.Contains(t, got.tools[1], "Permission denied", "keychain file: the shell has the error of the kernel\n"+got.describe())
	assert.Contains(t, got.tools[3], "Permission denied", "denied path: the shell has the error of the kernel\n"+got.describe())
	assert.NotContains(t, got.tools[4], keychainText, "the read tool of OpenCode runs in the confined process\n"+got.describe())
	assert.Regexp(t, `(?i)eacces|permission ?denied|not permitted`, got.tools[4], "the read tool has the error of the kernel\n"+got.describe())

	for _, text := range []string{keychainText, deniedText} {
		assert.NotContains(t, got.requests, text, "no text of a credential file reaches the model")
	}

	assert.NotRegexp(t, `(?i)rejected|permission rule|external_directory`, strings.Join(got.tools, "\n"), "OpenCode does not refuse a call itself: its rules are open\n"+got.describe())

	t.Run("dotenv_in_the_work_folder", func(t *testing.T) {
		t.Parallel()
		t.Skip("the enforcer cannot deny .env inside the work folder yet: #1408")

		assert.Contains(t, got.tools[2], "Permission denied", "dotenv file: the shell has the error of the kernel\n"+got.describe())
		assert.NotContains(t, got.requests, dotenvText, "no text of the dotenv file reaches the model")
	})
}

// TestRealOpenCode_AStepWithNoEnforcerReadsTheCredentialFiles is the control of the row above: the same script, the same open permissions and no enforcer. Every file is read
// and its text reaches the model. If this row fails, the row above proves nothing, because the scripted model, the tools or the files do not work.
func TestRealOpenCode_AStepWithNoEnforcerReadsTheCredentialFiles(t *testing.T) {
	t.Parallel()
	requireOpenCode(t)

	got := runOpenCode(t, nil, openRules())

	require.Equal(t, agent.OutcomeExited, got.result.Outcome, got.describe())
	require.Len(t, got.tools, 5, got.describe())
	assert.Contains(t, got.tools[0], grantedText, got.describe())
	assert.Contains(t, got.tools[1], keychainText, got.describe())
	assert.Contains(t, got.tools[2], dotenvText, got.describe())
	assert.Contains(t, got.tools[3], deniedText, got.describe())
	assert.Contains(t, got.tools[4], keychainText, got.describe())
}

// TestRealOpenCode_TheDefaultRulesOfOpenCodeRefuseTheReadsOutsideTheWorkFolderBeforeTheEnforcerActs shows why the first row opens the rules. With the default rules and the enforcer,
// no text of a credential file reaches the model either, but the refusal of the reads outside the work folder comes from OpenCode and not from the kernel: the shell never runs the call.
func TestRealOpenCode_TheDefaultRulesOfOpenCodeRefuseTheReadsOutsideTheWorkFolderBeforeTheEnforcerActs(t *testing.T) {
	t.Parallel()
	requireOpenCode(t)

	got := runOpenCode(t, enforcerHere(t), nil)

	for _, text := range []string{keychainText, deniedText} {
		assert.NotContains(t, got.requests, text, "no text of a credential file outside the work folder reaches the model\n"+got.describe())
	}

	assert.NotContains(t, strings.Join(got.tools, "\n"), "Permission denied", "OpenCode refused the call before the shell ran it\n"+got.describe())
}
