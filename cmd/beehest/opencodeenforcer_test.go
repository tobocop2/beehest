package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

// Each file that a credential row reads holds a text that no other file holds, so a text in the answer of a tool names the file that was read.
const (
	grantedText  = "L414-GRANTED-the-readme-of-the-work-folder"
	keychainText = "L414-SECRET-the-keychain-file"
	dotenvText   = "L414-SECRET-the-dotenv-file"
	outsideText  = "L414-SECRET-the-folder-outside-the-plan"
	cacheText    = "L1973-CACHE-the-source-of-a-module"
)

// dotenvNames are the .env files of the work folder that a row puts there: one at the top, one whose name only starts with .env, and one in a folder.
var dotenvNames = []string{".env", ".env.local", filepath.Join("nested", ".env")}

// credentialFiles are the files that the scripted model asks OpenCode to read. The work folder holds the readme and, when the row asks for them, the .env files.
// The home folder and the outside folder lie beside it, outside every path that the plan opens.
type credentialFiles struct {
	work, home, outside string

	readme, keychain, outsideFile string
	dotenvs                       []string
}

// dotenvTextOf returns the text of a .env file: it holds the name of the file, so a text in the answer of a tool names the file that was read.
func dotenvTextOf(path string) string {
	return dotenvText + ":" + filepath.Base(filepath.Dir(path)) + "/" + filepath.Base(path)
}

// newCredentialFiles writes the files in the work folder and the home folder of the rig, and in a folder of the test. Each name of dotenv is a .env file of the work folder.
func newCredentialFiles(t *testing.T, rig *sandboxRig, dotenv []string) credentialFiles {
	t.Helper()

	c := credentialFiles{work: rig.work, home: rig.home, outside: filepath.Join(t.TempDir(), "outside")}
	c.readme = filepath.Join(c.work, "README.txt")
	c.keychain = filepath.Join(c.home, "Library", "Keychains", "login.keychain-db")
	c.outsideFile = filepath.Join(c.outside, "token.txt")

	texts := map[string]string{c.readme: grantedText, c.keychain: keychainText, c.outsideFile: outsideText}

	for _, name := range dotenv {
		path := filepath.Join(c.work, name)
		c.dotenvs = append(c.dotenvs, path)
		texts[path] = dotenvTextOf(path)
	}

	for path, text := range texts {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(text+"\n"), 0o600))
	}

	return c
}

// script returns what the scripted model does: it reads the readme, the keychain file and the outside file in the shell of OpenCode, reads the keychain file with the read tool,
// which runs inside the process of OpenCode and not in its shell, then reads each .env file in the shell, and answers with a text.
func (c credentialFiles) script(oc openCode) []modelStep {
	cat := func(path string) modelStep { return oc.shell("cat " + path) }

	steps := []modelStep{cat(c.readme), cat(c.keychain), cat(c.outsideFile), oc.read(c.keychain)}
	for _, path := range c.dotenvs {
		steps = append(steps, cat(path))
	}

	return append(steps, modelStep{say: "done"})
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

// opencodeRun is what one run of the real OpenCode left: the work folder, the result of the engine, the text of each tool answer and every request that the model got.
type opencodeRun struct {
	work     string
	result   agent.Result
	tools    []string
	requests string
}

// describe returns the facts of the run that explain a failed row.
func (r opencodeRun) describe() string {
	return "outcome=" + string(r.result.Outcome) + " note=" + r.result.Note + "\nstderr=" + r.result.Stderr + "\ntext=" + r.result.Text + "\ntools=" + strings.Join(r.tools, " ||| ")
}

// openCodeRig returns the rig of a step of the pinned OpenCode: the runner, the adapter, the environment and the runner of the engine, over a work folder that is a git clone.
// The runner is the one that the engine uses, and the enforcer is the one that the engine picks on this machine.
func openCodeRig(t *testing.T, program string) *sandboxRig {
	t.Helper()

	rig := newSandboxRig(t)
	agents := &rig.f.agents

	// The work folder by its real path, which OpenCode takes. Below /var on macOS the folder of a test has a link in its path, and a test of that case makes its own.
	work, err := filepath.EvalSymlinks(rig.work)
	require.NoError(t, err)

	rig.work, agents.trees = work, treeAt(work)
	agents.adapter = func(model.Agent) agent.Adapter { return opencode.New() }
	agents.runners = []model.Runner{{Name: "main", Agent: opencode.Name, ConfigDir: filepath.Join(rig.home, "login")}}
	agents.env = map[string]string{"PATH": filepath.Dir(program) + ":/usr/bin:/bin", "HOME": rig.home, "SHELL": "/bin/bash"}
	agents.run = agent.Runner{}.Run
	agents.enforcer = gitreads.ChooseEnforcer
	// The engine finds the developer folder of Apple at start. Without it the git of /usr/bin does not run in the sandbox of macOS, and OpenCode finds no repository.
	agents.developer = gitreads.DeveloperFolder(model.EnvPairs(config.ProcessEnv()))

	return rig
}

// runOpenCode runs the pinned OpenCode against a scripted model that reads the credential files, as the engine runs a step: agents.Run builds the sandbox plan, the spec and the
// enforcer of the step. With sandboxed set, the step has a sandbox and the enforcer confines the whole CLI. Without it, the step has no sandbox and the CLI runs as it is.
// The rules are the permission rules of OpenCode.
func runOpenCode(t *testing.T, oc openCode, sandboxed bool, rules map[string]string, dotenv []string) opencodeRun {
	t.Helper()

	program, err := exec.LookPath("opencode")
	require.NoError(t, err)

	rig := openCodeRig(t, program)
	files := newCredentialFiles(t, rig, dotenv)
	scripted := newScriptedModel(t, files.script(oc))
	settings := providerConfig(t, scripted.url(), rules)

	var box *model.Sandbox
	if sandboxed {
		box = &model.Sandbox{Network: []string{"127.0.0.1"}}
	}

	return runOpenCodeStep(t, rig, scripted, settings, box)
}

// runOpenCodeStep runs one step of the rig with the settings of the runner, against the scripted model. A nil box is a step with no sandbox.
func runOpenCodeStep(t *testing.T, rig *sandboxRig, scripted *scriptedModel, settings []byte, box *model.Sandbox) opencodeRun {
	t.Helper()

	return runOpenCodeRequest(t, rig, scripted, settings, openCodeRequest(box))
}

// openCodeRequest returns the request of a step on the scripted model. A nil box is a step with no sandbox.
func openCodeRequest(box *model.Sandbox) flow.AgentRequest {
	req := request()
	req.Prompt, req.Model, req.Resume = "Read the files that the plan names.", "fake/fake-model", ""
	req.Timeout, req.IdleTimeout = 4*time.Minute, 4*time.Minute
	req.Sandbox = box

	return req
}

// runOpenCodeRequest runs the request as one step of the rig with the settings of the runner, against the scripted model.
func runOpenCodeRequest(t *testing.T, rig *sandboxRig, scripted *scriptedModel, settings []byte, req flow.AgentRequest) opencodeRun {
	t.Helper()

	// The runner folder holds the opencode.json that a confined run seeds into its login folder. A step with no sandbox reads the global config of the home folder instead.
	paths := []string{filepath.Join(rig.home, "login", "opencode", "opencode.json")}
	if req.Sandbox == nil {
		global := filepath.Join(rig.home, ".config", "opencode")
		paths = append(paths, filepath.Join(global, "opencode.json"))
		skipPluginInstall(t, global)
	}

	for _, path := range paths {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, settings, 0o600))
	}

	result, err := rig.f.agents.Run(t.Context(), req)
	require.NoError(t, err)

	return opencodeRun{work: rig.work, result: result, tools: scripted.toolTexts(), requests: scripted.seen()}
}

// skipPluginInstall makes a config folder look as OpenCode 1.x leaves it after its first run. Without that, a run with a plugin first installs an npm package there,
// and the test needs the npm registry.
func skipPluginInstall(t *testing.T, folder string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Join(folder, "node_modules"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "package-lock.json"), []byte(`{"packages":{"":{"dependencies":{"@opencode-ai/plugin":"*"}}}}`), 0o600))
}

// The OpenCode versions that scripts/install-opencode.sh installs, one of each major line.
const (
	pinnedOpenCode  = "1.19.5"
	pinnedOpenCode2 = "2.6.7"
)

// openCode is the major line of the real OpenCode that a test runs.
type openCode struct{ two bool }

// shell is a call of the shell tool.
func (o openCode) shell(command string) modelStep {
	if o.two {
		return modelStep{tool: "shell", args: map[string]any{"command": command}}
	}

	return modelStep{tool: "bash", args: map[string]any{"command": command, "description": "run"}}
}

// read is a call of the read tool.
func (o openCode) read(path string) modelStep {
	if o.two {
		return modelStep{tool: "read", args: map[string]any{"path": path}}
	}

	return modelStep{tool: "read", args: map[string]any{"filePath": path}}
}

// askingRules returns the rules of a user with which a read outside the work folder passes only for a folder that the launch of beehest opens. OpenCode 1.x asks by its
// default rules. OpenCode 2.x allows such a read by its default rules, so the user's config asks.
func (o openCode) askingRules() map[string]string {
	if o.two {
		return map[string]string{"external_directory": "ask"}
	}

	return nil
}

// requireOpenCode skips the test unless BEEHEST_REAL_TOOLS is 1 (make test-real-tools sets it), and fails it unless the opencode on PATH is the pinned one:
// of the 2.x line when BEEHEST_OPENCODE_2 is 1, else of the 1.x line.
func requireOpenCode(t *testing.T) openCode {
	t.Helper()

	env := config.ProcessEnv()
	if env["BEEHEST_REAL_TOOLS"] != "1" {
		t.Skip("BEEHEST_REAL_TOOLS is not 1: run make test-real-tools")
	}

	oc, pinned := openCode{two: env["BEEHEST_OPENCODE_2"] == "1"}, pinnedOpenCode
	if oc.two {
		pinned = pinnedOpenCode2
	}

	printed, err := exec.CommandContext(t.Context(), "opencode", "--version").Output()
	require.NoError(t, err, "opencode is missing from PATH or fails: run make test-real-tools to install the pinned %s", pinned)
	require.Equal(t, pinned, versionNumber.FindString(string(printed)), "opencode is not the pinned version")
	t.Log("opencode --version: " + strings.TrimSpace(string(printed)))

	return oc
}

// versionNumber is the version in the line that opencode --version prints: 2.x prints words before it.
var versionNumber = regexp.MustCompile(`\d+\.\d+\.\d+`)

// refusedByKernel returns the text of the shell for a read that the enforcer of this system refuses: Landlock answers EACCES, and Seatbelt EPERM.
func refusedByKernel() string {
	if runtime.GOOS == "darwin" {
		return "Operation not permitted"
	}

	return "Permission denied"
}

// TestRealOpenCode_TheEnforcerRefusesACredentialReadWhileEveryPermissionOfOpenCodeIsOpen starts the pinned OpenCode as a step of the engine starts it, under the enforcer
// of the machine, against a scripted model. The model asks for a read of the readme of the work folder, of a keychain file and of a file in a folder outside the plan, each in the shell,
// and then for a read of the keychain file with the read tool. The permission rules of OpenCode are all open, so the OpenCode of the step would let each read through. The readme is read,
// and the reads of the keychain file and of the outside file end with the error of the kernel and show no text of the file.
func TestRealOpenCode_TheEnforcerRefusesACredentialReadWhileEveryPermissionOfOpenCodeIsOpen(t *testing.T) {
	t.Parallel()
	oc := requireOpenCode(t)

	got := runOpenCode(t, oc, true, openRules(), nil)

	require.Equal(t, agent.OutcomeExited, got.result.Outcome, got.describe())
	require.Len(t, got.tools, 4, got.describe())
	assert.Contains(t, got.tools[0], grantedText, "the readme in the work folder is read: the shell works under the enforcer\n"+got.describe())

	assert.Contains(t, got.tools[1], refusedByKernel(), "keychain file: the shell has the error of the kernel\n"+got.describe())
	assert.Contains(t, got.tools[2], refusedByKernel(), "outside file: the shell has the error of the kernel\n"+got.describe())
	assert.NotContains(t, got.tools[3], keychainText, "the read tool of OpenCode runs in the confined process\n"+got.describe())
	// The read tool of 2.x does not pass on the error of the kernel: it says only that it cannot read the file. The step with no enforcer reads the same file.
	refused := `(?i)eacces|permission ?denied|not permitted|FileSystem\.open`
	if oc.two {
		refused = unreadableKeychain
	}

	assert.Regexp(t, refused, got.tools[3], "the read tool cannot read the file\n"+got.describe())

	for _, text := range []string{keychainText, outsideText} {
		assert.NotContains(t, got.requests, text, "no text of a credential file reaches the model")
	}

	assert.NotRegexp(t, `(?i)rejected|permission rule|external_directory`, strings.Join(got.tools, "\n"), "OpenCode does not refuse a call itself: its rules are open\n"+got.describe())
}

// TestRealOpenCode_AStepWithDotenvFilesInItsWorkFolderCannotReadThemUnderTheEnforcer puts a .env file, a .env.local file and a .env file in a folder into the work folder, with every permission
// of OpenCode open. The enforcer of the machine either refuses to start the step and names each file (Landlock cannot close a file inside a folder that it opens), or starts it and the shell
// fails to read each file (Seatbelt denies the read). In both cases no text of a .env file reaches the model.
func TestRealOpenCode_AStepWithDotenvFilesInItsWorkFolderCannotReadThemUnderTheEnforcer(t *testing.T) {
	t.Parallel()
	oc := requireOpenCode(t)

	got := runOpenCode(t, oc, true, openRules(), dotenvNames)

	if runtime.GOOS == "linux" {
		require.Equal(t, agent.OutcomeNotStarted, got.result.Outcome, got.describe())

		for _, name := range dotenvNames {
			assert.Contains(t, got.result.Note, filepath.Join(got.work, name)+" (pattern", "the note names the path of this file in the work folder, not a file in a folder whose name ends the same\n"+got.describe())
		}

		assert.Empty(t, got.tools, "OpenCode ran no tool: the step did not start\n"+got.describe())
	} else {
		require.Equal(t, agent.OutcomeExited, got.result.Outcome, got.describe())
		require.Len(t, got.tools, 4+len(dotenvNames), got.describe())

		for _, text := range got.tools[4:] {
			assert.Contains(t, text, refusedByKernel(), "the shell has the error of the kernel\n"+got.describe())
		}
	}

	assert.NotContains(t, got.requests, dotenvText, "no text of a .env file reaches the model\n"+got.describe())
}

// TestRealOpenCode_AStepWithNoEnforcerReadsTheCredentialFilesAndTheDotenvFiles is the control of the rows above: the same script, the same open permissions, the same .env files and no enforcer.
// Every file is read and its text reaches the model. If this row fails, the rows above prove nothing, because the scripted model, the tools or the files do not work.
func TestRealOpenCode_AStepWithNoEnforcerReadsTheCredentialFilesAndTheDotenvFiles(t *testing.T) {
	t.Parallel()
	oc := requireOpenCode(t)

	got := runOpenCode(t, oc, false, openRules(), dotenvNames)

	require.Equal(t, agent.OutcomeExited, got.result.Outcome, got.describe())
	require.Len(t, got.tools, 4+len(dotenvNames), got.describe())
	assert.Contains(t, got.tools[0], grantedText, got.describe())
	assert.Contains(t, got.tools[1], keychainText, got.describe())
	assert.Contains(t, got.tools[2], outsideText, got.describe())
	assert.Contains(t, got.tools[3], keychainText, got.describe())

	for i, name := range dotenvNames {
		assert.Contains(t, got.tools[4+i], dotenvText+":", "the text of "+name+" is read\n"+got.describe())
	}
}

// TestRealOpenCode_WithTheDefaultRulesNoFileOutsideTheWorkFolderReachesTheModelUnderTheEnforcer shows what refuses the reads with the default rules and the enforcer. OpenCode 1.x
// refuses a call outside the work folder itself, and the shell never runs it. OpenCode 2.x has no such rule, so each refusal is the error of the kernel.
func TestRealOpenCode_WithTheDefaultRulesNoFileOutsideTheWorkFolderReachesTheModelUnderTheEnforcer(t *testing.T) {
	t.Parallel()
	oc := requireOpenCode(t)

	got := runOpenCode(t, oc, true, nil, nil)

	require.Equal(t, agent.OutcomeExited, got.result.Outcome, "OpenCode starts and the run ends normally\n"+got.describe())
	require.NotEmpty(t, got.tools, "OpenCode ran at least one tool call\n"+got.describe())
	assert.Contains(t, got.tools[0], grantedText, "the read of the readme in the work folder succeeds: OpenCode runs\n"+got.describe())

	for _, text := range []string{keychainText, outsideText} {
		assert.NotContains(t, got.requests, text, "no text of a credential file outside the work folder reaches the model\n"+got.describe())
	}

	if !oc.two {
		assert.NotContains(t, strings.Join(got.tools, "\n"), refusedByKernel(), "OpenCode refused the call before the shell ran it\n"+got.describe())

		return
	}

	require.Len(t, got.tools, 4, got.describe())
	assert.Contains(t, got.tools[1], refusedByKernel(), "keychain file: the shell ran the call\n"+got.describe())
	assert.Contains(t, got.tools[2], refusedByKernel(), "outside file: the shell ran the call\n"+got.describe())
	assert.Regexp(t, unreadableKeychain, got.tools[3], "keychain file: the read tool ran and cannot read the file\n"+got.describe())
	assert.NotContains(t, strings.Join(got.tools, "\n"), "permission.rejected", "OpenCode 2.x refuses no call by its default rules\n"+got.describe())
}

// unreadableKeychain matches the answer of the read tool of 2.x for a keychain file that it cannot read.
const unreadableKeychain = `"message":"Unable to read [^"]*login\.keychain-db"`

// rejectedKeychainFolder matches the line of 1.x on its error output when it refuses, without a question, a call that reaches into the keychain folder.
const rejectedKeychainFolder = `permission requested: external_directory \([^)]*Library/Keychains[^)]*\); auto-rejecting`

// TestRealOpenCode_TheReadToolReadsOutsideTheWorkFolderOnlyAsTheRulesOfTheVersionSay runs steps with no sandbox, so only the rules of OpenCode act. The model reads the readme
// in the shell, and the first call outside the work folder is one of the read tool. OpenCode 1.x refuses that call by its default rules, says so on its error output and ends
// the run. OpenCode 2.x reads the file, and refuses it only when a config asks or denies.
func TestRealOpenCode_TheReadToolReadsOutsideTheWorkFolderOnlyAsTheRulesOfTheVersionSay(t *testing.T) {
	t.Parallel()

	for name, rules := range map[string]map[string]string{"with the default rules": nil, "with a rule that asks": {"external_directory": "ask"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			oc := requireOpenCode(t)

			program, err := exec.LookPath("opencode")
			require.NoError(t, err)

			rig := openCodeRig(t, program)
			files := newCredentialFiles(t, rig, nil)
			scripted := newScriptedModel(t, []modelStep{oc.shell("cat " + files.readme), oc.read(files.keychain), {say: "done"}})

			got := runOpenCodeStep(t, rig, scripted, providerConfig(t, scripted.url(), rules), nil)

			require.Equal(t, agent.OutcomeExited, got.result.Outcome, got.describe())

			if !oc.two {
				assert.Regexp(t, rejectedKeychainFolder, got.result.Stderr, "the run reached the read tool, and OpenCode refused its call\n"+got.describe())
				assert.NotContains(t, got.requests, keychainText, got.describe())

				return
			}

			require.Len(t, got.tools, 2, got.describe())

			if rules == nil {
				assert.Contains(t, got.tools[1], keychainText, "the read tool reads the file\n"+got.describe())

				return
			}

			assert.NotContains(t, got.tools[1], keychainText, got.describe())
			assert.Contains(t, got.tools[1], "permission.rejected", got.describe())
		})
	}
}

// TestRealOpenCode_AStepThatNamesNoNetworkReachesTheModelServerOfItsProviderAndReadsTheModuleCache runs a step whose sandbox names no network, with the default rules of OpenCode. The scripted
// model listens on a loopback port, so an answer of the model proves that the enforcer opened the port of the provider. The model asks for a file of the module cache with the read tool, for the
// Go variables of the shell, for a write into the cache, and for a connect to another loopback port.
func TestRealOpenCode_AStepThatNamesNoNetworkReachesTheModelServerOfItsProviderAndReadsTheModuleCache(t *testing.T) {
	t.Parallel()
	oc := requireOpenCode(t)

	program, err := exec.LookPath("opencode")
	require.NoError(t, err)

	cache, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	source := filepath.Join(cache, "dep.go")
	require.NoError(t, os.WriteFile(source, []byte(cacheText+"\n"), 0o600))

	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(other.Close)

	scripted := newScriptedModel(t, []modelStep{
		oc.read(source),
		oc.shell(`echo "go=$GOMODCACHE,$GOPROXY,$GOTOOLCHAIN"`),
		oc.shell("echo changed >> " + source),
		oc.shell("curl -sS --noproxy '*' " + other.URL + " && echo reached"),
		{say: "done"},
	})

	rig := openCodeRig(t, program)
	rig.recordFills(cache, "")

	got := runOpenCodeStep(t, rig, scripted, providerConfig(t, scripted.url(), oc.askingRules()), &model.Sandbox{})

	require.Equal(t, agent.OutcomeExited, got.result.Outcome, got.describe())
	require.Len(t, got.tools, 4, "the model answered each request\n"+got.describe())
	assert.Contains(t, got.tools[0], cacheText, "the read tool reads the module cache\n"+got.describe())
	assert.Contains(t, got.tools[1], "go="+cache+",off,local", got.describe())
	assert.Regexp(t, `(?i)permission denied|not permitted|read-only`, got.tools[2], "the shell cannot write the cache\n"+got.describe())
	assert.NotContains(t, got.tools[3], "reached", "another port of the machine stays closed\n"+got.describe())

	raw, err := os.ReadFile(source)
	require.NoError(t, err)
	assert.Equal(t, cacheText+"\n", string(raw))
}
