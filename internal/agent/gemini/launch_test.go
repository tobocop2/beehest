package gemini_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/gemini"
)

func TestPlain_WithNoOutputFileAddsNothing(t *testing.T) {
	t.Parallel()

	assert.Equal(t, agent.Launch{}, gemini.New(noFile).Plain(agent.LaunchInput{RunDir: t.TempDir(), Subagents: true}))
}

func TestPlain_OpensTheFolderOfEachOutputFileOnce(t *testing.T) {
	t.Parallel()

	write := []string{"/out/b/one.json", "/out/a/two.json", "/out/b/three.json"}
	want := []string{"--include-directories", "/out/a", "--include-directories", "/out/b"}

	assert.Equal(t, want, gemini.New(noFile).Plain(agent.LaunchInput{RunDir: t.TempDir(), Write: write, Subagents: true}).Args)
}

func TestLaunch_TheAnswerCarriesTheOutputsOnlyWhenTheRunMayNotEdit(t *testing.T) {
	t.Parallel()

	reads := agent.LaunchInput{RunDir: t.TempDir(), Write: []string{"/out/a/y.json"}}
	edits := agent.LaunchInput{RunDir: t.TempDir(), Write: []string{"/out/a/y.json"}, Edits: true}

	for name, launch := range map[string]func(agent.LaunchInput) agent.Launch{
		"plain": gemini.New(noFile).Plain,
		"sandbox": func(in agent.LaunchInput) agent.Launch {
			return gemini.New(noFile).Sandbox(agent.SandboxPlan{Temp: "/state/temp"}, in)
		},
	} {
		assert.Equal(t, "/out/a/y.json", launch(reads).AnswerFile, name)
		assert.Contains(t, launch(reads).PromptEnd, "alone on the last line", name)
		assert.Empty(t, launch(edits).AnswerFile, name)
		assert.Empty(t, launch(edits).PromptEnd, name)
	}
}

func TestSandbox_TurnsTheNativeSandboxOffAndKeepsTheTemporaryFilesInTheTemporaryFolderOfThePlan(t *testing.T) {
	t.Parallel()

	runDir := t.TempDir()
	plan := agent.SandboxPlan{Work: "/work", Temp: "/state/temp"}

	got := gemini.New(noFile).Sandbox(plan, agent.LaunchInput{RunDir: runDir, Subagents: true})

	assert.Equal(t, map[string]string{"GEMINI_CLI_HOME": "/state/temp/login", "GEMINI_SANDBOX": "false", "GEMINI_CLI_TRUST_WORKSPACE": "true", "TMPDIR": "/state/temp", "TMPPREFIX": "/state/temp/zsh"}, got.Env)
	assert.Empty(t, got.Args)
	assert.Empty(t, got.LoginCopies)
	assert.Empty(t, got.LoginFiles)
}

func TestSandbox_TheModuleCacheIsOpenToTheFileToolsAndToTheGoCommand(t *testing.T) {
	t.Parallel()

	plan := agent.SandboxPlan{Work: "/work", Temp: "/state/temp", ModuleCache: "/state/gomodcache/proj"}

	got := gemini.New(noFile).Sandbox(plan, agent.LaunchInput{RunDir: "/run", Write: []string{"/out/a/x.json"}, Edits: true, Subagents: true})

	assert.Equal(t, []string{"--include-directories", "/out/a", "--include-directories", "/state/gomodcache/proj"}, got.Args)

	for name, value := range map[string]string{"GOMODCACHE": "/state/gomodcache/proj", "GOPROXY": "off", "GOTOOLCHAIN": "local", "GOFLAGS": "", "GOCACHE": "/state/temp/go-build"} {
		assert.Contains(t, got.Env, name)
		assert.Equal(t, value, got.Env[name], name)
	}
}

func TestSandbox_EachDeclaredSkillIsCopiedToTheFolderThatGeminiReads(t *testing.T) {
	t.Parallel()

	in := agent.LaunchInput{RunDir: "/run", Skills: []string{"/home/o/.gemini/skills/review", "/home/o/.gemini/skills/fix"}, Edits: true, Subagents: true}
	adapter := gemini.New(noFile)

	assert.Equal(t, map[string]string{".gemini/skills/review": "/home/o/.gemini/skills/review", ".gemini/skills/fix": "/home/o/.gemini/skills/fix"},
		adapter.Sandbox(agent.SandboxPlan{Temp: "/state/temp"}, in).LoginCopies)
	assert.Equal(t, agent.Launch{}, adapter.Plain(in), "Gemini loads the skill from the folder of the runner itself")
}

func TestLaunch_AStepThatMayNotEditGetsThePolicyThatLetsThePlanModeLoadASkill(t *testing.T) {
	t.Parallel()

	const rule = "[[rule]]\ntoolName = \"activate_skill\"\ndecision = \"allow\"\npriority = 100\nmodes = [\"plan\"]\n"

	skills := []string{"/home/o/.gemini/skills/review"}

	for name, launch := range map[string]func(agent.LaunchInput) agent.Launch{
		"plain": gemini.New(noFile).Plain,
		"sandbox": func(in agent.LaunchInput) agent.Launch {
			return gemini.New(noFile).Sandbox(agent.SandboxPlan{Temp: "/state/temp"}, in)
		},
	} {
		reads := launch(agent.LaunchInput{RunDir: "/run", Skills: skills, Subagents: true})
		assert.Equal(t, []string{"--admin-policy", "/run/gemini-policy.toml"}, reads.Args, name)
		assert.Equal(t, rule, reads.Files["gemini-policy.toml"], name)

		assert.NotContains(t, launch(agent.LaunchInput{RunDir: "/run", Subagents: true}).Files, "gemini-policy.toml", "%s: no skill needs no policy", name)
		assert.Empty(t, launch(agent.LaunchInput{RunDir: "/run", Skills: skills, Edits: true, Subagents: true}).Args, "%s: the yolo mode allows the tool", name)
	}
}

func TestSandbox_OpensTheFolderOfEachOutputFileLikeThePlainLaunch(t *testing.T) {
	t.Parallel()

	runDir := t.TempDir()
	adapter := gemini.New(noFile)
	write := []string{"/out/b/one.json", "/out/a/two.json"}

	assert.Equal(t, []string{"--include-directories", "/out/a", "--include-directories", "/out/b"}, adapter.Sandbox(agent.SandboxPlan{Temp: "/state/temp"}, agent.LaunchInput{RunDir: runDir, Write: write, Subagents: true}).Args)
	assert.Empty(t, adapter.Plain(agent.LaunchInput{RunDir: runDir, Write: write, Subagents: true}).Env, "a run with no sandbox sets no variable")
}
