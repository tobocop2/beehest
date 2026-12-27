package opencode_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/opencode"
)

// closedEnv is what a sandboxed run sets so that no file of the owner or of the checkout changes the run.
func closedEnv() map[string]string {
	return map[string]string{
		"OPENCODE_DISABLE_PROJECT_CONFIG":  "1",
		"OPENCODE_DISABLE_CLAUDE_CODE":     "1",
		"OPENCODE_DISABLE_EXTERNAL_SKILLS": "1",
		"OPENCODE_DISABLE_AUTOUPDATE":      "1",
		"OPENCODE_DISABLE_MODELS_FETCH":    "1",
		"OPENCODE_DISABLE_LSP_DOWNLOAD":    "1",
	}
}

func TestLaunch_EveryStepLoadsThePluginThatEndsALongWaitOfOpenCode(t *testing.T) {
	t.Parallel()

	in := agent.LaunchInput{RunDir: "/run", Edits: true, Subagents: true}
	plain, box := opencode.New().Plain(in), opencode.New().Sandbox(agent.SandboxPlan{Work: "/w", Temp: "/tmp/box"}, in)

	assert.Equal(t, map[string]string{"OPENCODE_CONFIG_CONTENT": `{"plugin":["file:///run/limits"]}`}, plain.Env, "nothing else changes in a run with no sandbox")
	assert.JSONEq(t, `{"plugin":["file:///run/limits"]}`, box.Env["OPENCODE_CONFIG_CONTENT"])

	for _, launch := range []agent.Launch{plain, box} {
		assert.Contains(t, launch.Files["limits/index.js"], `= {"longWait":60000,"types":["provider.rate-limit",`)
		assert.NotContains(t, launch.Files["limits/index.js"], "LIMIT_RULES")
	}

	assert.Len(t, plain.Files, 1, "a run with no sandbox uses the config folder of the user as it is")
	assert.Empty(t, plain.LoginCopies)
}

// OpenCode 1.x installs an npm package in a config folder with no node_modules folder, or with a lock file that does not list the package. A run with a plugin waits for that.
func TestLaunch_TheNewConfigFolderOfASandboxedStepNeedsNoNpmInstall(t *testing.T) {
	t.Parallel()

	box := opencode.New().Sandbox(agent.SandboxPlan{Work: "/w", Temp: "/tmp/box"}, agent.LaunchInput{RunDir: "/run"})

	assert.Equal(t, map[string]string{"opencode": "/run/installed"}, box.LoginCopies)
	assert.Contains(t, box.Files, "installed/node_modules/.keep")
	assert.JSONEq(t, `{"packages":{"":{"dependencies":{"@opencode-ai/plugin":"*"}}}}`, box.Files["installed/package-lock.json"])
}

func TestLaunch_AStepWithNoEditsDeniesThemInTheInlineConfigInEveryMode(t *testing.T) {
	t.Parallel()

	const (
		rules  = `"edit":"deny","task":"deny","subagent":"deny"`
		denied = `"agent":{"build":{"permission":{` + rules + `}}},"mode":{"build":{"permission":{` + rules + `}}},"default_agent":"build","plugin":["file:///run/limits"]`
	)

	write := []string{"/state/outputs/7.review/output.json"}
	skills := []string{"/home/o/login/skills/review"}
	cases := map[string]struct {
		in   agent.LaunchInput
		want string
	}{
		"no file and no skill": {agent.LaunchInput{RunDir: "/run"}, `{"permission":{` + rules + `},` + denied + `}`},
		"an output file": {
			agent.LaunchInput{RunDir: "/run", Write: write},
			`{"permission":{` + rules + `,"external_directory":{"/state/outputs/7.review/*":"allow"}},` + denied + `}`,
		},
		"a skill": {agent.LaunchInput{RunDir: "/run", Skills: skills}, `{"permission":{` + rules + `},` + denied + `,"skills":["/run/skills"]}`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			plain := opencode.New().Plain(tc.in)
			box := opencode.New().Sandbox(agent.SandboxPlan{Work: "/w", Temp: "/tmp/box"}, tc.in)

			assert.JSONEq(t, tc.want, plain.Env["OPENCODE_CONFIG_CONTENT"], "no sandbox")
			assert.JSONEq(t, tc.want, box.Env["OPENCODE_CONFIG_CONTENT"], "sandbox")
			assert.NotContains(t, plain.Env, "OPENCODE_PERMISSION", "OpenCode 2.x does not read this variable")
		})
	}
}

func TestLaunch_AStepWithNoEditsGetsTheShellCommandThatWritesItsOutputFileInEveryMode(t *testing.T) {
	t.Parallel()

	const command = "with your JSON object in place of {}:\n\n" + `printf '%s\n' '{}' > '/state/it'\''s/output.json'` + "\n\n" +
		`Keep the single quotes around the JSON, and write an apostrophe inside it as \u0027.` + "\n"

	write := []string{"/state/it's/output.json"}
	cases := map[string]struct {
		in    agent.LaunchInput
		shell bool
	}{
		"no edits and an output file": {agent.LaunchInput{RunDir: "/run", Write: write}, true},
		"no edits and no output file": {agent.LaunchInput{RunDir: "/run"}, false},
		"edits and an output file":    {agent.LaunchInput{RunDir: "/run", Write: write, Edits: true}, false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			plain := opencode.New().Plain(tc.in)
			box := opencode.New().Sandbox(agent.SandboxPlan{Work: "/w", Temp: "/tmp/box"}, tc.in)

			assert.Equal(t, plain.PromptEnd, box.PromptEnd, "a sandbox changes nothing in the text")
			assert.Empty(t, plain.AnswerFile+box.AnswerFile, "the shell writes the file")

			if !tc.shell {
				assert.Empty(t, plain.PromptEnd)

				return
			}

			assert.Contains(t, plain.PromptEnd, "Only the shell tool can write the output file.")
			assert.Contains(t, plain.PromptEnd, command, "the path is one word for the shell")
		})
	}
}

func TestLaunch_AStepThatMayStartNoSubagentDeniesTheToolInTheInlineConfigInEveryMode(t *testing.T) {
	t.Parallel()

	const (
		rules  = `"task":"deny","subagent":"deny"`
		denied = `"agent":{"build":{"permission":{` + rules + `}}},"mode":{"build":{"permission":{` + rules + `}}},"plugin":["file:///run/limits"]`
	)

	cases := map[string]struct {
		in   agent.LaunchInput
		want string
	}{
		"no file and no skill": {agent.LaunchInput{RunDir: "/run", Edits: true}, `{"permission":{` + rules + `},` + denied + `}`},
		"an output file": {
			agent.LaunchInput{RunDir: "/run", Write: []string{"/state/outputs/7.review/output.json"}, Edits: true},
			`{"permission":{` + rules + `,"external_directory":{"/state/outputs/7.review/*":"allow"}},` + denied + `}`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			box := opencode.New().Sandbox(agent.SandboxPlan{Work: "/w", Temp: "/tmp/box"}, tc.in)

			assert.JSONEq(t, tc.want, opencode.New().Plain(tc.in).Env["OPENCODE_CONFIG_CONTENT"], "no sandbox")
			assert.JSONEq(t, tc.want, box.Env["OPENCODE_CONFIG_CONTENT"], "sandbox")
		})
	}
}

func TestSandbox_ClosesTheRunAndMovesTheCacheAndStateIntoTheTemporaryFolder(t *testing.T) {
	t.Parallel()

	launch := opencode.New().Sandbox(agent.SandboxPlan{Work: "/w", Temp: "/tmp/box"}, agent.LaunchInput{RunDir: "/run", Edits: true, Subagents: true})

	env := closedEnv()
	env["XDG_CONFIG_HOME"] = filepath.Join("/tmp/box", "login")
	env["OPENCODE_CONFIG_DIR"] = filepath.Join("/tmp/box", "login", "opencode")
	env["TMPDIR"] = "/tmp/box"
	env["TMPPREFIX"] = filepath.Join("/tmp/box", "zsh")
	env["XDG_CACHE_HOME"] = filepath.Join("/tmp/box", "cache")
	env["XDG_STATE_HOME"] = filepath.Join("/tmp/box", "state")
	env["OPENCODE_TEST_HOME"] = filepath.Join("/tmp/box", "login")
	env["OPENCODE_CONFIG_CONTENT"] = `{"plugin":["file:///run/limits"]}`

	assert.Equal(t, env, launch.Env)
	assert.Empty(t, launch.Args)
	assert.NotContains(t, launch.Env, "OPENCODE_PURE")
}

func TestSandbox_NamesTheFolderOfTheSeededConfigAsTheConfigFolder(t *testing.T) {
	t.Parallel()

	adapter := opencode.New()
	plan := agent.SandboxPlan{Work: "/w", Temp: "/tmp/box"}
	launch := adapter.Sandbox(plan, agent.LaunchInput{RunDir: "/run"})

	assert.Contains(t, adapter.Profile().Seed, "opencode/opencode.json")
	assert.Equal(t, filepath.Join(plan.LoginFolder(), "opencode"), launch.Env["OPENCODE_CONFIG_DIR"],
		"OpenCode 2.5.1 reads opencode.json from the folder that OPENCODE_CONFIG_DIR names, so it names the folder of the seeded copy")
}

func TestLaunch_OpensTheFolderOfEachOutputFileThroughTheInlineConfigInEveryMode(t *testing.T) {
	t.Parallel()

	const want = `{"permission":{"external_directory":{"/state/outputs/7.review/*":"allow"}},"plugin":["file:///run/limits"]}`

	adapter := opencode.New()
	write := []string{"/state/outputs/7.review/output.json"}

	assert.JSONEq(t, want, adapter.Sandbox(agent.SandboxPlan{Work: "/w"}, agent.LaunchInput{RunDir: "/run", Write: write, Edits: true, Subagents: true}).Env["OPENCODE_CONFIG_CONTENT"], "sandbox")

	open := adapter.Plain(agent.LaunchInput{RunDir: "/run", Write: write, Edits: true, Subagents: true})
	assert.JSONEq(t, want, open.Env["OPENCODE_CONFIG_CONTENT"], "no sandbox")
	assert.NotContains(t, open.Env, "OPENCODE_CONFIG_DIR", "a run with no sandbox stays open: only the output folder is added")
}

func TestSandbox_AStepThatDeclaresASkillGetsItInAFolderThatOpenCodeLists(t *testing.T) {
	t.Parallel()

	launch := opencode.New().Sandbox(agent.SandboxPlan{Work: "/w", Temp: "/tmp/box"}, agent.LaunchInput{RunDir: "/run", Skills: []string{"/home/o/login/skills/review"}, Edits: true, Subagents: true})

	assert.Equal(t, map[string]string{"skills/review": "/home/o/login/skills/review"}, launch.Copies, "the runner copies the skill into the run folder, which the plan opens")
	assert.JSONEq(t, `{"skills":["/run/skills"],"plugin":["file:///run/limits"]}`, launch.Env["OPENCODE_CONFIG_CONTENT"], "the inline config names the folder of the copy, the placement that OpenCode 2.5.1 lists")
	assert.Equal(t, "1", launch.Env["OPENCODE_DISABLE_PROJECT_CONFIG"], "the run stays closed")
}

func TestPlain_AStepThatDeclaresASkillGetsItInAFolderThatOpenCodeLists(t *testing.T) {
	t.Parallel()

	write := []string{"/state/outputs/7.review/output.json"}
	launch := opencode.New().Plain(agent.LaunchInput{RunDir: "/run", Write: write, Skills: []string{"/home/o/login/skills/review", "/home/o/login/skills/fix"}, Edits: true, Subagents: true})

	assert.Equal(t, map[string]string{"skills/review": "/home/o/login/skills/review", "skills/fix": "/home/o/login/skills/fix"}, launch.Copies)
	assert.JSONEq(t, `{"permission":{"external_directory":{"/state/outputs/7.review/*":"allow"}},"skills":["/run/skills"],"plugin":["file:///run/limits"]}`, launch.Env["OPENCODE_CONFIG_CONTENT"],
		"one inline config carries the output folder and the skills folder")
	assert.NotContains(t, launch.Env, "OPENCODE_CONFIG_DIR", "a run with no sandbox stays open")
}

func TestSandbox_TheModuleCacheIsOpenToTheFileToolsAndToTheGoCommand(t *testing.T) {
	t.Parallel()

	plan := agent.SandboxPlan{Work: "/w", Temp: "/tmp/box", ModuleCache: "/state/gomodcache/proj"}

	for name, tc := range map[string]struct {
		write []string
		want  string
	}{
		"no output file": {nil, `{"permission":{"external_directory":{"/state/gomodcache/proj/*":"allow"}},"plugin":["file:///run/limits"]}`},
		"an output file": {[]string{"/state/outputs/7/output.json"}, `{"permission":{"external_directory":{"/state/outputs/7/*":"allow","/state/gomodcache/proj/*":"allow"}},"plugin":["file:///run/limits"]}`},
	} {
		got := opencode.New().Sandbox(plan, agent.LaunchInput{RunDir: "/run", Write: tc.write, Edits: true, Subagents: true})

		assert.JSONEq(t, tc.want, got.Env["OPENCODE_CONFIG_CONTENT"], name)

		for variable, value := range map[string]string{"GOMODCACHE": "/state/gomodcache/proj", "GOPROXY": "off", "GOTOOLCHAIN": "local", "GOFLAGS": "", "GOCACHE": "/tmp/box/go-build"} {
			assert.Contains(t, got.Env, variable, name)
			assert.Equal(t, value, got.Env[variable], variable)
		}
	}
}
